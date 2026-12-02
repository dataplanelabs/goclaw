package methods

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"

	"github.com/nextlevelbuilder/goclaw/internal/bus"
	"github.com/nextlevelbuilder/goclaw/internal/config"
	"github.com/nextlevelbuilder/goclaw/internal/gateway"
	"github.com/nextlevelbuilder/goclaw/internal/i18n"
	"github.com/nextlevelbuilder/goclaw/internal/store"
	"github.com/nextlevelbuilder/goclaw/pkg/protocol"
)

var cronSlugRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

const (
	cronHistoryLimitDefault = store.DefaultCronInjectTargetHistoryLimit
	cronHistoryLimitMin     = 5
	cronHistoryLimitMax     = 200
)

// normalizeCronHistoryLimit resolves the per-cron history look-back: default
// when unset/non-positive, clamped to a sane range otherwise.
func normalizeCronHistoryLimit(v *int) int {
	if v == nil || *v <= 0 {
		return cronHistoryLimitDefault
	}
	if *v < cronHistoryLimitMin {
		return cronHistoryLimitMin
	}
	if *v > cronHistoryLimitMax {
		return cronHistoryLimitMax
	}
	return *v
}

// validateCronDelivery returns a localized error message when deliver=true is
// set but the channel/target fields are empty. Returns "" when the spec is
// internally consistent (deliver=false ignores empty fields).
func validateCronDelivery(deliver bool, channel, to, locale string) string {
	if !deliver {
		return ""
	}
	if channel == "" {
		return i18n.T(locale, i18n.MsgCronDeliverChannelRequired)
	}
	if to == "" {
		return i18n.T(locale, i18n.MsgCronDeliverToRequired)
	}
	return ""
}

// CronMethods handles cron.list, cron.create, cron.update, cron.delete, cron.toggle.
type CronMethods struct {
	service  store.CronStore
	eventBus bus.EventPublisher
	cfg      *config.Config
}

func NewCronMethods(service store.CronStore, eventBus bus.EventPublisher, cfg *config.Config) *CronMethods {
	return &CronMethods{service: service, eventBus: eventBus, cfg: cfg}
}

func (m *CronMethods) Register(router *gateway.MethodRouter) {
	router.Register(protocol.MethodCronList, m.handleList)
	router.Register(protocol.MethodCronCreate, m.handleCreate)
	router.Register(protocol.MethodCronUpdate, m.handleUpdate)
	router.Register(protocol.MethodCronDelete, m.handleDelete)
	router.Register(protocol.MethodCronToggle, m.handleToggle)
	router.Register(protocol.MethodCronStatus, m.handleStatus)
	router.Register(protocol.MethodCronRun, m.handleRun)
	router.Register(protocol.MethodCronRuns, m.handleRuns)
}

func (m *CronMethods) handleList(ctx context.Context, client *gateway.Client, req *protocol.RequestFrame) {
	var params struct {
		IncludeDisabled bool `json:"includeDisabled"`
	}
	if req.Params != nil {
		json.Unmarshal(req.Params, &params)
	}

	userID := ""
	if !canSeeAll(client.Role(), m.cfg.Gateway.OwnerIDs, client.UserID()) {
		userID = client.UserID()
	}
	jobs := m.service.ListJobs(ctx, params.IncludeDisabled, "", userID)

	client.SendResponse(protocol.NewOKResponse(req.ID, map[string]any{
		"jobs":   jobs,
		"status": m.service.Status(),
	}))
}

func (m *CronMethods) handleCreate(ctx context.Context, client *gateway.Client, req *protocol.RequestFrame) {
	locale := store.LocaleFromContext(ctx)
	var params struct {
		Name                string             `json:"name"`
		Schedule            store.CronSchedule `json:"schedule"`
		Message             string             `json:"message"`
		Deliver             bool               `json:"deliver"`
		DeliverChannel      string             `json:"deliverChannel"`
		DeliverTo           string             `json:"deliverTo"`
		WakeHeartbeat       bool               `json:"wakeHeartbeat"`
		Stateless           *bool              `json:"stateless"`           // default true for new crons
		InjectTargetHistory *bool              `json:"injectTargetHistory"` // default true for new crons
		// InjectTargetHistoryLimit defaults to 100, clamped to [5, 200].
		InjectTargetHistoryLimit *int   `json:"injectTargetHistoryLimit"`
		AgentID                  string `json:"agentId"`
		// WriteOnlyHash is an opaque hash supplied by external reconcilers
		// (gcplane) to detect drift in write-only fields. Stored as-is.
		WriteOnlyHash string `json:"writeOnlyHash"`
		// BlockedTools: tool names or globs the registry refuses during this job's runs.
		BlockedTools []string `json:"blockedTools"`
	}
	if req.Params != nil {
		json.Unmarshal(req.Params, &params)
	}

	if params.Name == "" {
		client.SendResponse(protocol.NewErrorResponse(req.ID, protocol.ErrInvalidRequest, i18n.T(locale, i18n.MsgRequired, "name")))
		return
	}
	if !cronSlugRe.MatchString(params.Name) {
		client.SendResponse(protocol.NewErrorResponse(req.ID, protocol.ErrInvalidRequest, i18n.T(locale, i18n.MsgInvalidSlug, "name")))
		return
	}
	if params.Message == "" {
		client.SendResponse(protocol.NewErrorResponse(req.ID, protocol.ErrInvalidRequest, i18n.T(locale, i18n.MsgMsgRequired)))
		return
	}
	if msg := validateCronDelivery(params.Deliver, params.DeliverChannel, params.DeliverTo, locale); msg != "" {
		client.SendResponse(protocol.NewErrorResponse(req.ID, protocol.ErrInvalidRequest, msg))
		return
	}

	if err := store.ValidateBlockedTools(params.BlockedTools); err != nil {
		client.SendResponse(protocol.NewErrorResponse(req.ID, protocol.ErrInvalidRequest, i18n.T(locale, i18n.MsgInvalidRequest, err.Error())))
		return
	}

	job, err := m.service.AddJob(ctx, params.Name, params.Schedule, params.Message, params.Deliver, params.DeliverChannel, params.DeliverTo, params.AgentID, client.UserID())
	if err != nil {
		client.SendResponse(protocol.NewErrorResponse(req.ID, protocol.ErrInvalidRequest, err.Error()))
		return
	}

	// Apply extra fields not in AddJob signature via an immediate patch.
	// Default stateless=true for new crons (saves tokens); override with explicit false.
	statelessVal := true
	if params.Stateless != nil {
		statelessVal = *params.Stateless
	}
	injectTargetHistoryVal := true
	if params.InjectTargetHistory != nil {
		injectTargetHistoryVal = *params.InjectTargetHistory
	}
	injectTargetHistoryLimitVal := normalizeCronHistoryLimit(params.InjectTargetHistoryLimit)
	{
		patch := store.CronJobPatch{
			Stateless:                &statelessVal,
			InjectTargetHistory:      &injectTargetHistoryVal,
			InjectTargetHistoryLimit: &injectTargetHistoryLimitVal,
		}
		if params.WakeHeartbeat {
			patch.WakeHeartbeat = &params.WakeHeartbeat
		}
		if params.WriteOnlyHash != "" {
			patch.WriteOnlyHash = &params.WriteOnlyHash
		}
		if len(params.BlockedTools) > 0 {
			patch.BlockedTools = &params.BlockedTools
		}
		if updated, pErr := m.service.UpdateJob(ctx, job.ID, patch); pErr == nil {
			job = updated
		}
	}

	client.SendResponse(protocol.NewOKResponse(req.ID, map[string]any{
		"job": job,
	}))
	emitAudit(m.eventBus, client, "cron.created", "cron", job.ID)
}

func (m *CronMethods) handleDelete(ctx context.Context, client *gateway.Client, req *protocol.RequestFrame) {
	locale := store.LocaleFromContext(ctx)
	var params struct {
		JobID string `json:"jobId"`
	}
	if req.Params != nil {
		json.Unmarshal(req.Params, &params)
	}

	if params.JobID == "" {
		client.SendResponse(protocol.NewErrorResponse(req.ID, protocol.ErrInvalidRequest, i18n.T(locale, i18n.MsgRequired, "jobId")))
		return
	}

	if !canSeeAll(client.Role(), m.cfg.Gateway.OwnerIDs, client.UserID()) {
		job, ok := m.service.GetJob(ctx, params.JobID)
		if !ok || job.UserID != client.UserID() {
			client.SendResponse(protocol.NewErrorResponse(req.ID, protocol.ErrUnauthorized, i18n.T(locale, i18n.MsgPermissionDenied, "cron job")))
			return
		}
	}

	if err := m.service.RemoveJob(ctx, params.JobID); err != nil {
		client.SendResponse(protocol.NewErrorResponse(req.ID, protocol.ErrNotFound, err.Error()))
		return
	}

	client.SendResponse(protocol.NewOKResponse(req.ID, map[string]any{
		"deleted": true,
	}))
	emitAudit(m.eventBus, client, "cron.deleted", "cron", params.JobID)
}

func (m *CronMethods) handleToggle(ctx context.Context, client *gateway.Client, req *protocol.RequestFrame) {
	locale := store.LocaleFromContext(ctx)
	var params struct {
		JobID   string `json:"jobId"`
		Enabled bool   `json:"enabled"`
	}
	if req.Params != nil {
		json.Unmarshal(req.Params, &params)
	}

	if params.JobID == "" {
		client.SendResponse(protocol.NewErrorResponse(req.ID, protocol.ErrInvalidRequest, i18n.T(locale, i18n.MsgRequired, "jobId")))
		return
	}

	if !canSeeAll(client.Role(), m.cfg.Gateway.OwnerIDs, client.UserID()) {
		job, ok := m.service.GetJob(ctx, params.JobID)
		if !ok || job.UserID != client.UserID() {
			client.SendResponse(protocol.NewErrorResponse(req.ID, protocol.ErrUnauthorized, i18n.T(locale, i18n.MsgPermissionDenied, "cron job")))
			return
		}
	}

	if err := m.service.EnableJob(ctx, params.JobID, params.Enabled); err != nil {
		code := protocol.ErrInvalidRequest
		if errors.Is(err, store.ErrCronJobNotFound) {
			code = protocol.ErrNotFound
		}
		client.SendResponse(protocol.NewErrorResponse(req.ID, code, err.Error()))
		return
	}

	client.SendResponse(protocol.NewOKResponse(req.ID, map[string]any{
		"jobId":   params.JobID,
		"enabled": params.Enabled,
	}))
	emitAudit(m.eventBus, client, "cron.toggled", "cron", params.JobID)
}

func (m *CronMethods) handleStatus(_ context.Context, client *gateway.Client, req *protocol.RequestFrame) {
	client.SendResponse(protocol.NewOKResponse(req.ID, m.service.Status()))
}

func (m *CronMethods) handleUpdate(ctx context.Context, client *gateway.Client, req *protocol.RequestFrame) {
	locale := store.LocaleFromContext(ctx)
	var params struct {
		JobID string             `json:"jobId"`
		ID    string             `json:"id"` // alias (matching TS)
		Patch store.CronJobPatch `json:"patch"`
	}
	if req.Params != nil {
		json.Unmarshal(req.Params, &params)
	}

	jobID := params.JobID
	if jobID == "" {
		jobID = params.ID
	}
	if jobID == "" {
		client.SendResponse(protocol.NewErrorResponse(req.ID, protocol.ErrInvalidRequest, i18n.T(locale, i18n.MsgRequired, "jobId")))
		return
	}

	if !canSeeAll(client.Role(), m.cfg.Gateway.OwnerIDs, client.UserID()) {
		existing, ok := m.service.GetJob(ctx, jobID)
		if !ok || existing.UserID != client.UserID() {
			client.SendResponse(protocol.NewErrorResponse(req.ID, protocol.ErrUnauthorized, i18n.T(locale, i18n.MsgPermissionDenied, "cron job")))
			return
		}
	}

	// Validate post-patch state: load existing, apply patch values where present, validate result.
	existing, ok := m.service.GetJob(ctx, jobID)
	if ok {
		deliver := existing.Deliver
		if params.Patch.Deliver != nil {
			deliver = *params.Patch.Deliver
		}
		channel := existing.DeliverChannel
		if params.Patch.DeliverChannel != nil {
			channel = *params.Patch.DeliverChannel
		}
		to := existing.DeliverTo
		if params.Patch.DeliverTo != nil {
			to = *params.Patch.DeliverTo
		}
		if msg := validateCronDelivery(deliver, channel, to, locale); msg != "" {
			client.SendResponse(protocol.NewErrorResponse(req.ID, protocol.ErrInvalidRequest, msg))
			return
		}
	}

	if params.Patch.BlockedTools != nil {
		if err := store.ValidateBlockedTools(*params.Patch.BlockedTools); err != nil {
			client.SendResponse(protocol.NewErrorResponse(req.ID, protocol.ErrInvalidRequest, i18n.T(locale, i18n.MsgInvalidRequest, err.Error())))
			return
		}
	}

	if params.Patch.InjectTargetHistoryLimit != nil {
		normalized := normalizeCronHistoryLimit(params.Patch.InjectTargetHistoryLimit)
		params.Patch.InjectTargetHistoryLimit = &normalized
	}

	job, err := m.service.UpdateJob(ctx, jobID, params.Patch)
	if err != nil {
		code := protocol.ErrInvalidRequest
		if errors.Is(err, store.ErrCronJobNotFound) {
			code = protocol.ErrNotFound
		}
		client.SendResponse(protocol.NewErrorResponse(req.ID, code, err.Error()))
		return
	}

	client.SendResponse(protocol.NewOKResponse(req.ID, map[string]any{
		"job": job,
	}))
	emitAudit(m.eventBus, client, "cron.updated", "cron", jobID)
}

func (m *CronMethods) handleRun(ctx context.Context, client *gateway.Client, req *protocol.RequestFrame) {
	locale := store.LocaleFromContext(ctx)
	var params struct {
		JobID string `json:"jobId"`
		ID    string `json:"id"`
		Mode  string `json:"mode"` // "force" or "due" (default)
	}
	if req.Params != nil {
		json.Unmarshal(req.Params, &params)
	}

	jobID := params.JobID
	if jobID == "" {
		jobID = params.ID
	}
	if jobID == "" {
		client.SendResponse(protocol.NewErrorResponse(req.ID, protocol.ErrInvalidRequest, i18n.T(locale, i18n.MsgRequired, "jobId")))
		return
	}

	force := params.Mode == "force"

	// Validate job exists before responding
	job, ok := m.service.GetJob(ctx, jobID)
	if !ok {
		client.SendResponse(protocol.NewErrorResponse(req.ID, protocol.ErrInvalidRequest, i18n.T(locale, i18n.MsgJobNotFound)))
		return
	}

	if !canSeeAll(client.Role(), m.cfg.Gateway.OwnerIDs, client.UserID()) {
		if job.UserID != client.UserID() {
			client.SendResponse(protocol.NewErrorResponse(req.ID, protocol.ErrUnauthorized, i18n.T(locale, i18n.MsgPermissionDenied, "cron job")))
			return
		}
	}

	// Respond immediately — job execution happens in background
	client.SendResponse(protocol.NewOKResponse(req.ID, map[string]any{
		"ok":  true,
		"ran": true,
	}))
	emitAudit(m.eventBus, client, "cron.run", "cron", jobID)

	// Preserve tenant scope for async execution.
	tenantID := store.TenantIDFromContext(ctx)
	go func() {
		bgCtx := store.WithTenantID(context.Background(), tenantID)
		if _, _, err := m.service.RunJob(bgCtx, jobID, force); err != nil {
			slog.Warn("cron.run background error", "jobId", jobID, "error", err)
		}
	}()
}

func (m *CronMethods) handleRuns(ctx context.Context, client *gateway.Client, req *protocol.RequestFrame) {
	var params struct {
		JobID  string `json:"jobId"`
		ID     string `json:"id"`
		Limit  int    `json:"limit"`
		Offset int    `json:"offset"`
	}
	if req.Params != nil {
		json.Unmarshal(req.Params, &params)
	}

	jobID := params.JobID
	if jobID == "" {
		jobID = params.ID
	}

	entries, total := m.service.GetRunLog(ctx, jobID, params.Limit, params.Offset)
	client.SendResponse(protocol.NewOKResponse(req.ID, map[string]any{
		"entries": entries,
		"total":   total,
	}))
}
