package providers

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakeClock struct {
	now    time.Time
	sleeps []time.Duration
}

func (c *fakeClock) sleep(_ context.Context, d time.Duration) error {
	c.sleeps = append(c.sleeps, d)
	c.now = c.now.Add(d)
	return nil
}

type scriptedProvider struct {
	name  string
	model string
	errs  []error
	calls int
}

func (p *scriptedProvider) Chat(_ context.Context, req ChatRequest) (*ChatResponse, error) {
	i := p.calls
	p.calls++
	if i < len(p.errs) && p.errs[i] != nil {
		return nil, p.errs[i]
	}
	return &ChatResponse{Content: p.name + "/" + req.Model, FinishReason: "stop"}, nil
}

func (p *scriptedProvider) ChatStream(ctx context.Context, req ChatRequest, onChunk func(StreamChunk)) (*ChatResponse, error) {
	return p.Chat(ctx, req)
}
func (p *scriptedProvider) DefaultModel() string { return p.model }
func (p *scriptedProvider) Name() string         { return p.name }

func err5xx(status int) error {
	return &HTTPError{Status: status, Body: "primary: " + htmlGateway502}
}

func newBackoffTestProvider(primary, backup Provider, b ServerErrorBackoff, clock *fakeClock) *ModelFallbackProvider {
	p := NewModelFallbackProvider(
		FallbackCandidate{ProviderName: "primary", Model: "m1", Provider: primary},
		[]FallbackCandidate{{ProviderName: "backup", Model: "m2", Provider: backup}},
		0, false,
	).WithServerErrorBackoff(b)
	p.sleep = clock.sleep
	return p
}

func TestServerErrorBackoffSchedule(t *testing.T) {
	b := ServerErrorBackoff{Retries: 4, Base: 10 * time.Second}
	want := []time.Duration{10 * time.Second, 20 * time.Second, 30 * time.Second, 30 * time.Second}
	for i, w := range want {
		if got := b.Delay(i + 1); got != w {
			t.Errorf("Delay(%d) = %v, want %v", i+1, got, w)
		}
	}
	if got := b.TotalWait(); got != 90*time.Second {
		t.Errorf("TotalWait = %v, want 90s", got)
	}
	if got := DefaultServerErrorBackoff().TotalWait(); got != 10*time.Second {
		t.Errorf("default TotalWait = %v, want 10s", got)
	}
}

func TestServerErrorBackoffIsBounded(t *testing.T) {
	n := ServerErrorBackoff{Retries: 99, Base: time.Hour}.Normalized()
	if n.Retries != MaxServerErrorRetries || n.Base != MaxServerErrorDelay {
		t.Fatalf("Normalized = %+v", n)
	}
	if got := n.TotalWait(); got != 5*MaxServerErrorDelay {
		t.Errorf("worst-case TotalWait = %v, want %v", got, 5*MaxServerErrorDelay)
	}
	if z := (ServerErrorBackoff{Retries: -3, Base: -1}).Normalized(); z.Retries != 0 || z.Base != DefaultServerErrorBase {
		t.Errorf("negative values: %+v", z)
	}
}

func TestFallbackWaitsThenRecoversOnSamePrimary(t *testing.T) {
	clock := &fakeClock{}
	primary := &scriptedProvider{name: "primary", model: "m1", errs: []error{err5xx(502)}}
	backup := &scriptedProvider{name: "backup", model: "m2"}
	p := newBackoffTestProvider(primary, backup, ServerErrorBackoff{Retries: 2, Base: 5 * time.Second}, clock)

	resp, err := p.Chat(context.Background(), ChatRequest{})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Content != "primary/m1" {
		t.Fatalf("answer came from %q, want the primary after one backoff", resp.Content)
	}
	if primary.calls != 2 || backup.calls != 0 {
		t.Fatalf("calls primary=%d backup=%d, want 2 and 0", primary.calls, backup.calls)
	}
	if len(clock.sleeps) != 1 || clock.sleeps[0] != 5*time.Second {
		t.Fatalf("sleeps = %v, want [5s]", clock.sleeps)
	}
}

func TestFallbackMovesToNextCandidateAfterBackoffs(t *testing.T) {
	clock := &fakeClock{}
	always502 := []error{err5xx(502), err5xx(502), err5xx(502), err5xx(502)}
	primary := &scriptedProvider{name: "primary", model: "m1", errs: always502}
	backup := &scriptedProvider{name: "backup", model: "m2"}
	p := newBackoffTestProvider(primary, backup, ServerErrorBackoff{Retries: 2, Base: 5 * time.Second}, clock)

	resp, err := p.Chat(context.Background(), ChatRequest{})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Content != "backup/m2" {
		t.Fatalf("answer = %q, want the fallback candidate", resp.Content)
	}
	if primary.calls != 3 || backup.calls != 1 {
		t.Fatalf("calls primary=%d backup=%d, want 3 and 1", primary.calls, backup.calls)
	}
	if len(clock.sleeps) != 2 || clock.sleeps[0] != 5*time.Second || clock.sleeps[1] != 10*time.Second {
		t.Fatalf("sleeps = %v, want [5s 10s]", clock.sleeps)
	}
	if clock.now.Sub(time.Time{}) != 15*time.Second {
		t.Fatalf("total fake wait = %v, want 15s", clock.now.Sub(time.Time{}))
	}
}

func TestFallbackNoBackoffWhenRetriesZero(t *testing.T) {
	clock := &fakeClock{}
	primary := &scriptedProvider{name: "primary", model: "m1", errs: []error{err5xx(503)}}
	backup := &scriptedProvider{name: "backup", model: "m2"}
	p := newBackoffTestProvider(primary, backup, ServerErrorBackoff{Retries: 0, Base: time.Second}, clock)

	resp, err := p.Chat(context.Background(), ChatRequest{})
	if err != nil || resp.Content != "backup/m2" {
		t.Fatalf("resp=%v err=%v, want the fallback answer", resp, err)
	}
	if len(clock.sleeps) != 0 {
		t.Fatalf("sleeps = %v, want none", clock.sleeps)
	}
}

func TestFallbackKeepsOtherClassesAsToday(t *testing.T) {
	cases := []struct {
		name         string
		err          error
		wantBackup   bool
		wantErrSame  bool
		wantNoSleeps bool
	}{
		{"429 falls back with no server-error backoff", &HTTPError{Status: 429, Body: "slow"}, true, false, true},
		{"401 falls back with no backoff", &HTTPError{Status: 401, Body: "bad key"}, true, false, true},
		{"overloaded 503 falls back with no backoff", &HTTPError{Status: 503, Body: "overloaded"}, true, false, true},
		{"context overflow is returned as is", &HTTPError{Status: 400, Body: "prompt is too long"}, false, true, true},
		{"plain 400 is unclassified and returned as is", &HTTPError{Status: 400, Body: "bad request"}, false, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clock := &fakeClock{}
			primary := &scriptedProvider{name: "primary", model: "m1", errs: []error{tc.err}}
			backup := &scriptedProvider{name: "backup", model: "m2"}
			p := newBackoffTestProvider(primary, backup, ServerErrorBackoff{Retries: 3, Base: time.Second}, clock)
			resp, err := p.Chat(context.Background(), ChatRequest{})
			if tc.wantBackup && (err != nil || resp.Content != "backup/m2") {
				t.Fatalf("resp=%v err=%v, want fallback answer", resp, err)
			}
			if tc.wantErrSame && !errors.Is(err, tc.err) {
				t.Fatalf("err = %v, want %v", err, tc.err)
			}
			if tc.wantNoSleeps && len(clock.sleeps) != 0 {
				t.Fatalf("sleeps = %v, want none", clock.sleeps)
			}
		})
	}
}

func TestFallbackSleepIsCancelable(t *testing.T) {
	primary := &scriptedProvider{name: "primary", model: "m1", errs: []error{err5xx(500), err5xx(500)}}
	backup := &scriptedProvider{name: "backup", model: "m2"}
	p := NewModelFallbackProvider(
		FallbackCandidate{ProviderName: "primary", Model: "m1", Provider: primary},
		[]FallbackCandidate{{ProviderName: "backup", Model: "m2", Provider: backup}}, 0, false,
	).WithServerErrorBackoff(ServerErrorBackoff{Retries: 1, Base: time.Hour})
	ctx, cancel := context.WithCancel(context.Background())
	p.sleep = func(ctx context.Context, d time.Duration) error { cancel(); return sleepCtx(ctx, d) }

	if _, err := p.Chat(ctx, ChatRequest{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if backup.calls != 0 {
		t.Fatalf("backup called %d times after cancel", backup.calls)
	}
}

func TestFallbackStreamedPartialIsNotRetried(t *testing.T) {
	clock := &fakeClock{}
	primary := &partialStreamProvider{}
	backup := &scriptedProvider{name: "backup", model: "m2"}
	p := newBackoffTestProvider(primary, backup, ServerErrorBackoff{Retries: 2, Base: time.Second}, clock)

	_, err := p.ChatStream(context.Background(), ChatRequest{}, func(StreamChunk) {})
	if err == nil {
		t.Fatal("want the stream error back")
	}
	if primary.calls != 1 || backup.calls != 0 || len(clock.sleeps) != 0 {
		t.Fatalf("primary=%d backup=%d sleeps=%v, want 1, 0, none", primary.calls, backup.calls, clock.sleeps)
	}
}

type partialStreamProvider struct{ calls int }

func (p *partialStreamProvider) Chat(context.Context, ChatRequest) (*ChatResponse, error) {
	return nil, err5xx(502)
}
func (p *partialStreamProvider) ChatStream(_ context.Context, _ ChatRequest, onChunk func(StreamChunk)) (*ChatResponse, error) {
	p.calls++
	onChunk(StreamChunk{Content: "partial answer"})
	return nil, err5xx(502)
}
func (p *partialStreamProvider) DefaultModel() string { return "m1" }
func (p *partialStreamProvider) Name() string         { return "primary" }

func TestFallbackCooldownAfterServerError(t *testing.T) {
	clock := &fakeClock{}
	primary := &scriptedProvider{name: "primary", model: "m1", errs: []error{err5xx(502), err5xx(502), err5xx(502), err5xx(502)}}
	backup := &scriptedProvider{name: "backup", model: "m2"}
	p := NewModelFallbackProvider(
		FallbackCandidate{ProviderName: "primary", Model: "m1", Provider: primary},
		[]FallbackCandidate{{ProviderName: "backup", Model: "m2", Provider: backup}}, 0, true,
	).WithServerErrorBackoff(ServerErrorBackoff{Retries: 1, Base: time.Second})
	p.sleep = clock.sleep

	for run := 1; run <= 2; run++ {
		if resp, err := p.Chat(context.Background(), ChatRequest{}); err != nil || resp.Content != "backup/m2" {
			t.Fatalf("run %d: resp=%v err=%v", run, resp, err)
		}
	}
	callsBefore := primary.calls
	if resp, err := p.Chat(context.Background(), ChatRequest{}); err != nil || resp.Content != "backup/m2" {
		t.Fatalf("run 3: resp=%v err=%v", resp, err)
	}
	if primary.calls != callsBefore {
		t.Fatalf("primary called during its server_error cooldown (%d -> %d)", callsBefore, primary.calls)
	}
}
