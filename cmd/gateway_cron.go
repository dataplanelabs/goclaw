package cmd

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/google/uuid"

	"github.com/nextlevelbuilder/goclaw/internal/agent"
	"github.com/nextlevelbuilder/goclaw/internal/bus"
	"github.com/nextlevelbuilder/goclaw/internal/channels"
	"github.com/nextlevelbuilder/goclaw/internal/config"
	"github.com/nextlevelbuilder/goclaw/internal/providers"
	"github.com/nextlevelbuilder/goclaw/internal/scheduler"
	"github.com/nextlevelbuilder/goclaw/internal/sessions"
	"github.com/nextlevelbuilder/goclaw/internal/store"
)

const (
	// Fallback look-back when the per-cron InjectTargetHistoryLimit is unset (<=0).
	cronTargetHistoryDefaultLimit = store.DefaultCronInjectTargetHistoryLimit
	cronTargetHistoryCharsCap     = 6000
	// Per-message rune clamp so a single huge target-chat message (e.g. a pasted
	// document) can't blow the cron context budget. UTF-8/rune-safe.
	cronTargetHistoryMsgRunes = 600
)

// makeCronJobHandler creates a cron job handler that routes through the scheduler's cron lane.
// This ensures per-session concurrency control (same job can't run concurrently)
// and integration with /stop, /stopall commands.
// cronHeartbeatWakeFn holds the heartbeat wake function, set after ticker creation.
// Safe because cron jobs only fire after Start(), well after this is set.
var cronHeartbeatWakeFn func(agentID string)

func makeCronJobHandler(sched *scheduler.Scheduler, msgBus *bus.MessageBus, cfg *config.Config, channelMgr *channels.Manager, sessionMgr store.SessionStore, agentStore store.AgentStore, contactStore store.ContactStore) func(job *store.CronJob) (*store.CronJobResult, error) {
	return func(job *store.CronJob) (*store.CronJobResult, error) {
		agentID := job.AgentID
		if agentID == "" && agentStore != nil {
			// Resolve real default agent from DB instead of using literal "default" string.
			tenantCtx := store.WithTenantID(context.Background(), job.TenantID)
			if defaultAgent, err := agentStore.GetDefault(tenantCtx); err == nil {
				agentID = defaultAgent.AgentKey
			} else {
				agentID = cfg.ResolveDefaultAgentID()
			}
		} else if agentID == "" {
			agentID = cfg.ResolveDefaultAgentID()
		} else if id, err := uuid.Parse(agentID); err == nil && agentStore != nil {
			// Resolve agentKey from UUID so session key uses agentKey
			// (consistent with chat/WS/team paths, fixes cache invalidation mismatch).
			cronCtx := store.WithTenantID(context.Background(), job.TenantID)
			if ag, err := agentStore.GetByID(cronCtx, id); err == nil {
				agentID = ag.AgentKey
			}
		} else {
			agentID = config.NormalizeAgentID(agentID)
		}

		sessionKey := sessions.BuildCronSessionKey(agentID, job.ID)
		channel := job.DeliverChannel
		if channel == "" {
			channel = "cron"
		}

		peerKind := resolveCronPeerKind(cronContextForJob(job), job, contactStore)

		// Resolve channel type for system prompt context.
		channelType := resolveChannelType(channelMgr, channel)

		// Build cron context so the agent knows delivery target and requester.
		var extraPrompt string
		if job.Deliver && job.DeliverChannel != "" && job.DeliverTo != "" {
			extraPrompt = fmt.Sprintf(
				"[Cron Job]\nThis is scheduled job \"%s\" (ID: %s).\n"+
					"Requester: user %s on channel \"%s\" (chat %s).\n"+
					"Your response will be automatically delivered to that chat — just produce the content directly.",
				job.Name, job.ID, job.UserID, job.DeliverChannel, job.DeliverTo,
			)
		} else {
			extraPrompt = fmt.Sprintf(
				"[Cron Job]\nThis is scheduled job \"%s\" (ID: %s), created by user %s.\n"+
					"Delivery is not configured — respond normally.",
				job.Name, job.ID, job.UserID,
			)
		}

		// Build context with tenant scope and timeout so agent loop events are
		// scoped correctly and a hung agent can't block the cron scheduler forever.
		jobTimeout := cfg.Cron.JobTimeoutDuration()
		cronCtx, cancelCron := context.WithTimeout(context.Background(), jobTimeout)
		defer cancelCron()
		cronCtx = store.WithTenantID(cronCtx, job.TenantID)

		// Seed read-only target-chat history so the agent sees who already responded.
		// The cron runs in an isolated session and is otherwise blind to the group session.
		if job.InjectTargetHistory && job.Deliver && job.DeliverChannel != "" && job.DeliverTo != "" {
			targetKey := sessions.BuildSessionKey(agentID, job.DeliverChannel, sessions.PeerKind(peerKind), job.DeliverTo)
			limit := job.InjectTargetHistoryLimit
			if limit <= 0 {
				limit = cronTargetHistoryDefaultLimit
			}
			// GetHistory on the store-backed session manager hydrates from DB when the
			// session is cold (post-restart), so this is robust across pod restarts.
			history := sessionMgr.GetHistory(cronCtx, targetKey)
			block := buildCronTargetHistoryContext(history, limit)
			slog.Info("cron: target-history injection",
				"job", job.Name, "peer_kind", peerKind, "key", targetKey,
				"limit", limit, "msgs", len(history), "block_chars", len(block))
			if block != "" {
				extraPrompt += block
			}
		}

		// Stateless crons (the default) must start fresh each run: reset clears the
		// isolated cron session and Save persists the empty session to DB so a
		// restart won't reload stale history (#294). Non-stateless crons intentionally
		// carry history across runs, so they are NOT reset here.
		resetCronSessionIfStateless(cronCtx, sessionMgr, sessionKey, job.Stateless)

		// Schedule through cron lane — scheduler handles agent resolution and concurrency.
		// SenderID = "cron:<jobID>" gives the run distinct audit-trail provenance and
		// trips the cron-direct bypass in CheckFileWriterPermission / CheckCronPermission
		// so group-scoped crons can write memory/log files (pre-authorized at creation).
		outCh := sched.Schedule(cronCtx, scheduler.LaneCron, agent.RunRequest{
			SessionKey:        sessionKey,
			Message:           job.Payload.Message,
			Channel:           channel,
			ChannelType:       channelType,
			ChatID:            job.DeliverTo,
			PeerKind:          peerKind,
			UserID:            job.UserID,
			UserTimezone:      cronRunTimezone(job, cfg.Cron.DefaultTimezone),
			SenderID:          fmt.Sprintf("cron:%s", job.ID),
			RunID:             fmt.Sprintf("cron:%s", job.ID),
			Stream:            false,
			ExtraSystemPrompt: extraPrompt,
			BlockedTools:      job.BlockedTools,
			TraceName:         fmt.Sprintf("Cron [%s] - %s", job.Name, agentID),
			TraceTags:         []string{"cron"},
		})

		// Block until the scheduled run completes or the timeout fires.
		var outcome scheduler.RunOutcome
		select {
		case outcome = <-outCh:
		case <-cronCtx.Done():
			return nil, fmt.Errorf("cron job %s timed out after %s", job.Name, jobTimeout)
		}
		if outcome.Err != nil {
			return nil, outcome.Err
		}

		result := outcome.Result

		// If job wants delivery to a channel, send the agent response to the target chat.
		if job.Deliver && job.DeliverChannel != "" && job.DeliverTo != "" {
			deliverContent, deliverable := guardCronDelivery(result.Content, cfg.Cron.NoReplyKeywordsOrDefault())
			if !deliverable {
				slog.Warn("cron: delivery suppressed — internal/meta content (full text kept in run log)",
					"job_id", job.ID, "job_name", job.Name, "content_len", len(result.Content))
			}
			// Deliver when text survived the guard OR when media is present:
			// suppressing leaked text must never drop an attached poster/image.
			if deliverable || len(result.Media) > 0 {
				outMsg := bus.OutboundMessage{
					Channel:  job.DeliverChannel,
					ChatID:   job.DeliverTo,
					Content:  deliverContent, // empty when text suppressed; media still delivered
					TenantID: job.TenantID,
				}
				if peerKind == "group" {
					outMsg.Metadata = map[string]string{"group_id": job.DeliverTo}
				}
				appendMediaToOutbound(&outMsg, result.Media)
				msgBus.PublishOutbound(outMsg)
			}
		} else if job.Deliver {
			slog.Warn("cron: delivery configured but channel/chatID missing — output discarded",
				"job_id", job.ID, "job_name", job.Name, "channel", job.DeliverChannel, "to", job.DeliverTo)
		}

		cronResult := &store.CronJobResult{
			Content: result.Content,
		}
		if result.Usage != nil {
			cronResult.InputTokens = result.Usage.PromptTokens
			cronResult.OutputTokens = result.Usage.CompletionTokens
		}

		// wakeMode: trigger heartbeat after cron job completes.
		// Use original job.AgentID (UUID) — cronHeartbeatWakeFn expects UUID for ticker.Wake().
		if job.WakeHeartbeat && cronHeartbeatWakeFn != nil {
			cronHeartbeatWakeFn(job.AgentID)
		}

		return cronResult, nil
	}
}

// cronSessionResetter is the minimal session-store surface needed to clear a
// stateless cron's isolated session before each run.
type cronSessionResetter interface {
	Reset(ctx context.Context, key string)
	Save(ctx context.Context, key string) error
}

// resetCronSessionIfStateless clears and persists an empty cron session when the
// job is stateless. No-op for non-stateless jobs (they carry history across runs).
func resetCronSessionIfStateless(ctx context.Context, sessionMgr cronSessionResetter, sessionKey string, stateless bool) {
	if !stateless {
		return
	}
	sessionMgr.Reset(ctx, sessionKey)
	sessionMgr.Save(ctx, sessionKey)
}

// cronContextForJob builds a short tenant-scoped context for resolver lookups.
func cronContextForJob(job *store.CronJob) context.Context {
	return store.WithTenantID(context.Background(), job.TenantID)
}

func cronRunTimezone(job *store.CronJob, defaultTZ string) string {
	if job == nil {
		return ""
	}
	return agent.ResolveUserTimezone(job.Schedule.TZ, defaultTZ)
}

// resolveCronPeerKind returns "group" or "direct" for the cron's reply target.
// Order of precedence: legacy UserID prefix → channel_contacts.contact_type lookup
// by DeliverTo → fail-safe "direct". Legacy prefix kept for crons created before
// contact-aware seeding.
func resolveCronPeerKind(ctx context.Context, job *store.CronJob, contactStore store.ContactStore) string {
	if strings.HasPrefix(job.UserID, "group:") || strings.HasPrefix(job.UserID, "guild:") {
		return "group"
	}
	if contactStore == nil || job.DeliverTo == "" {
		return "direct"
	}
	contacts, err := contactStore.GetContactsBySenderIDs(ctx, []string{job.DeliverTo})
	if err != nil {
		slog.Warn("cron: contact peer-kind lookup failed", "job_id", job.ID, "deliver_to", job.DeliverTo, "error", err)
		return "direct"
	}
	c, ok := contacts[job.DeliverTo]
	if !ok {
		return "direct"
	}
	if c.ContactType == "group" {
		return "group"
	}
	return "direct"
}

// buildCronTargetHistoryContext formats the tail of a target chat's history into a
// clearly-labeled read-only block for the cron's system prompt. Returns "" when
// there is no usable history. Bounds output by limit (last N messages) and
// cronTargetHistoryCharsCap (total chars) to keep tokens in budget.
func buildCronTargetHistoryContext(history []providers.Message, limit int) string {
	if len(history) == 0 {
		return ""
	}
	if limit <= 0 {
		limit = cronTargetHistoryDefaultLimit
	}

	start := 0
	if len(history) > limit {
		start = len(history) - limit
	}
	recent := history[start:]

	// Walk newest-to-oldest so the char cap drops the OLDEST lines first.
	var lines []string
	total := 0
	for i := len(recent) - 1; i >= 0; i-- {
		content := strings.TrimSpace(recent[i].Content)
		if content == "" {
			continue
		}
		if r := []rune(content); len(r) > cronTargetHistoryMsgRunes {
			content = string(r[:cronTargetHistoryMsgRunes]) + "…"
		}
		line := recent[i].Role + ": " + content
		if total+len(line) > cronTargetHistoryCharsCap && len(lines) > 0 {
			break
		}
		lines = append(lines, line)
		total += len(line)
	}
	if len(lines) == 0 {
		return ""
	}

	// Restore chronological order (oldest first).
	for l, r := 0, len(lines)-1; l < r; l, r = l+1, r-1 {
		lines[l], lines[r] = lines[r], lines[l]
	}

	return "\n\n[Recent messages in the target chat — READ-ONLY context so you can see who already responded. Do NOT quote, echo, or list these; never print UIDs.]\n" +
		strings.Join(lines, "\n")
}
