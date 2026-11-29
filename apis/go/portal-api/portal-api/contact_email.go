package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/AndrewK4758/aklapper/packages/go/kit/cloudtasks"
	"github.com/AndrewK4758/aklapper/packages/go/kit/internalauth"
	"github.com/AndrewK4758/aklapper/packages/go/kit/mail"
	"github.com/AndrewK4758/aklapper/packages/go/kit/pg"
)

const (
	defaultContactEmailEnqueueTimeout = 1500 * time.Millisecond
	defaultContactEmailDirectTimeout  = 15 * time.Second
	contactEmailDirectConcurrencyCap  = 2
	contactEmailTaskPath              = "/internal/tasks/contact-thank-you"
)

type contactEmailConfig struct {
	Enabled          bool
	IsProduction     bool
	CloudTasksQueue  string
	GCPProjectID     string
	GCPRegion        string
	AIAskURL         string
	TasksInvokerSA   string
	MaxPerIP         int
	MaxPerRecipient  int
	MaxPerDay        int
	EnqueueTimeout   time.Duration
	DirectHTTPClient *http.Client
}

func loadContactEmailConfigFromEnv() contactEmailConfig {
	enabled := strings.EqualFold(strings.TrimSpace(os.Getenv("CONTACT_EMAIL_ENABLED")), "true")
	region := strings.TrimSpace(os.Getenv("GCP_REGION"))
	if region == "" {
		region = "us-central1"
	}
	return contactEmailConfig{
		Enabled:         enabled,
		IsProduction:    internalauth.IsProductionEnv(),
		CloudTasksQueue: strings.TrimSpace(os.Getenv("CLOUD_TASKS_QUEUE")),
		GCPProjectID:    strings.TrimSpace(os.Getenv("GCP_PROJECT_ID")),
		GCPRegion:       region,
		AIAskURL:        strings.TrimRight(strings.TrimSpace(os.Getenv("AI_ASK_URL")), "/"),
		TasksInvokerSA:  strings.TrimSpace(os.Getenv("GCP_TASKS_INVOKER_SERVICE_ACCOUNT")),
		MaxPerIP:        parsePositiveEnvInt("CONTACT_EMAIL_IP_MAX", pg.DefaultContactEmailMaxPerIP),
		MaxPerRecipient: parsePositiveEnvInt("CONTACT_EMAIL_RCPT_MAX", pg.DefaultContactEmailMaxPerRecipient),
		MaxPerDay:       parsePositiveEnvInt("CONTACT_EMAIL_DAILY_MAX", pg.DefaultContactEmailMaxPerDay),
		EnqueueTimeout:  defaultContactEmailEnqueueTimeout,
	}
}

func parsePositiveEnvInt(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}

type contactEmailDispatcher struct {
	store          *pg.Store
	cfg            contactEmailConfig
	enqueuer       cloudtasks.Enqueuer
	explicitSecret string
	directClient   *http.Client
	sem            chan struct{}
	wg             sync.WaitGroup
}

func newContactEmailDispatcherFromEnv(store *pg.Store, explicitSecret string) *contactEmailDispatcher {
	cfg := loadContactEmailConfigFromEnv()
	var enq cloudtasks.Enqueuer
	if cfg.Enabled && cfg.CloudTasksQueue != "" && cfg.AIAskURL != "" && cfg.TasksInvokerSA != "" {
		enq = &cloudtasks.Client{
			QueuePath:           cfg.CloudTasksQueue,
			ProjectID:           cfg.GCPProjectID,
			Region:              cfg.GCPRegion,
			TargetURL:           cfg.AIAskURL,
			ServiceAccountEmail: cfg.TasksInvokerSA,
			Timeout:             cfg.EnqueueTimeout,
		}
	}
	return newContactEmailDispatcher(store, cfg, enq, explicitSecret)
}

func newContactEmailDispatcher(
	store *pg.Store,
	cfg contactEmailConfig,
	enqueuer cloudtasks.Enqueuer,
	explicitSecret string,
) *contactEmailDispatcher {
	if cfg.MaxPerIP <= 0 {
		cfg.MaxPerIP = pg.DefaultContactEmailMaxPerIP
	}
	if cfg.MaxPerRecipient <= 0 {
		cfg.MaxPerRecipient = pg.DefaultContactEmailMaxPerRecipient
	}
	if cfg.MaxPerDay <= 0 {
		cfg.MaxPerDay = pg.DefaultContactEmailMaxPerDay
	}
	if cfg.EnqueueTimeout <= 0 {
		cfg.EnqueueTimeout = defaultContactEmailEnqueueTimeout
	}
	cfg.AIAskURL = strings.TrimRight(strings.TrimSpace(cfg.AIAskURL), "/")
	directClient := cfg.DirectHTTPClient
	if directClient == nil {
		directClient = &http.Client{Timeout: defaultContactEmailDirectTimeout}
	}
	return &contactEmailDispatcher{
		store:          store,
		cfg:            cfg,
		enqueuer:       enqueuer,
		explicitSecret: explicitSecret,
		directClient:   directClient,
		sem:            make(chan struct{}, contactEmailDirectConcurrencyCap),
	}
}

// Wait blocks until all in-flight non-prod direct async dispatches complete.
func (d *contactEmailDispatcher) Wait() {
	if d == nil {
		return
	}
	d.wg.Wait()
}

func sha256Hex32(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])[:32]
}

func (d *contactEmailDispatcher) dispatchContactThankYou(
	ctx context.Context,
	submissionID, clientIP, recipientEmail, corrID string,
	now time.Time,
) {
	if d == nil || d.store == nil || submissionID == "" {
		return
	}
	idempotencyKey := "contact-thank-you/" + submissionID

	// Dark-launch disabled or unconfigured non-prod short-circuit (zero cap burn).
	if !d.cfg.Enabled || (!d.cfg.IsProduction && d.enqueuer == nil && d.cfg.CloudTasksQueue == "" && d.cfg.AIAskURL == "") {
		_ = d.store.InsertSkippedUnconfiguredDelivery(ctx, submissionID, idempotencyKey, now)
		logPortalSeam("RULE_DIVERGENCE", "portal.contact_email.dispatch_decision", map[string]any{
			"submissionId":  submissionID,
			"correlationId": corrID,
			"branch":        "skipped_unconfigured",
			"status":        pg.ContactEmailStatusSkippedUnconfigured,
		})
		return
	}

	// Production fail-closed guard: never spawn detached goroutines in prod.
	if d.cfg.IsProduction && d.enqueuer == nil && (d.cfg.CloudTasksQueue == "" || d.cfg.AIAskURL == "" || d.cfg.TasksInvokerSA == "") {
		logPortalSeam("UNSOUND_CONDITION", "portal.contact_email.queue_unconfigured_in_prod", map[string]any{
			"submissionId":  submissionID,
			"correlationId": corrID,
			"status":        pg.ContactEmailStatusSkippedUnconfigured,
		})
		_ = d.store.InsertSkippedUnconfiguredDelivery(ctx, submissionID, idempotencyKey, now)
		logPortalSeam("RULE_DIVERGENCE", "portal.contact_email.dispatch_decision", map[string]any{
			"submissionId":  submissionID,
			"correlationId": corrID,
			"branch":        "skipped_unconfigured",
			"status":        pg.ContactEmailStatusSkippedUnconfigured,
		})
		return
	}

	canonicalEmail := mail.NormalizeRecipientEmail(recipientEmail)
	reserveRes, reserveErr := d.store.ReserveContactEmailSlotTx(ctx, pg.ReserveContactEmailInput{
		SubmissionID:    submissionID,
		IdempotencyKey:  idempotencyKey,
		IPKey:           "contact_email:ip:" + sha256Hex32(clientIP),
		RecipientKey:    "contact_email:rcpt:" + sha256Hex32(canonicalEmail),
		DayKey:          "contact_email:day:" + now.UTC().Format("2006-01-02"),
		MaxPerIP:        d.cfg.MaxPerIP,
		IPWindow:        time.Hour,
		MaxPerRecipient: d.cfg.MaxPerRecipient,
		RecipientWindow: 24 * time.Hour,
		MaxPerDay:       d.cfg.MaxPerDay,
		Now:             now,
	})
	if reserveErr != nil {
		logPortalSeam("BOUNDARY_FAULT", "portal.contact_email.reserve_failed", map[string]any{
			"submissionId":  submissionID,
			"correlationId": corrID,
			"errorCode":     "reserve_failed",
		})
		return
	}
	dispatchBranch := "enqueued"
	dispatchStatus := pg.ContactEmailStatusPending
	if !reserveRes.Allowed {
		dispatchBranch = "skipped_" + reserveRes.CapErrorCode + "_owner_enqueued"
		dispatchStatus = pg.ContactEmailStatusSkippedCap
	}

	payload := cloudtasks.TaskPayload{
		SubmissionID:  submissionID,
		CorrelationID: corrID,
	}

	if d.enqueuer != nil {
		enqCtx, cancel := context.WithTimeout(ctx, d.cfg.EnqueueTimeout)
		enqErr := d.enqueuer.EnqueueContactThankYou(enqCtx, payload)
		cancel()
		if enqErr != nil {
			markCtx, markCancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			_, _ = d.store.MarkContactEmailEnqueueFailedTx(markCtx, submissionID, now)
			markCancel()
			logPortalSeam("DELTA_AUDIT_GAP", "portal.contact_email.enqueue_failed", map[string]any{
				"submissionId":  submissionID,
				"correlationId": corrID,
				"status":        pg.ContactEmailStatusFailed,
				"errorCode":     "enqueue_failed",
			})
			logPortalSeam("RULE_DIVERGENCE", "portal.contact_email.dispatch_decision", map[string]any{
				"submissionId":  submissionID,
				"correlationId": corrID,
				"branch":        "enqueue_failed",
				"status":        pg.ContactEmailStatusFailed,
			})
			return
		}
		fields := map[string]any{
			"submissionId":  submissionID,
			"correlationId": corrID,
			"branch":        dispatchBranch,
			"status":        dispatchStatus,
		}
		if !reserveRes.Allowed {
			fields["errorCode"] = reserveRes.CapErrorCode
		}
		logPortalSeam("RULE_DIVERGENCE", "portal.contact_email.dispatch_decision", fields)
		return
	}

	// Non-prod direct async dispatch to ai-ask (bounded semaphore + WaitGroup drained on shutdown).
	d.wg.Add(1)
	go d.dispatchDirectNonProd(payload)
	fields := map[string]any{
		"submissionId":  submissionID,
		"correlationId": corrID,
		"branch":        dispatchBranch,
		"status":        dispatchStatus,
	}
	if !reserveRes.Allowed {
		fields["errorCode"] = reserveRes.CapErrorCode
	}
	logPortalSeam("RULE_DIVERGENCE", "portal.contact_email.dispatch_decision", fields)
}

func (d *contactEmailDispatcher) dispatchDirectNonProd(payload cloudtasks.TaskPayload) {
	defer d.wg.Done()
	d.sem <- struct{}{}
	defer func() { <-d.sem }()

	body, err := json.Marshal(payload)
	if err != nil {
		return
	}
	reqCtx, cancel := context.WithTimeout(context.Background(), defaultContactEmailDirectTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, d.cfg.AIAskURL+contactEmailTaskPath, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if secret, secErr := internalauth.ResolveSecret(d.explicitSecret); secErr == nil {
		if tok, signErr := internalauth.Sign(internalauth.RoleService, "portal-api-contact-email", time.Minute, secret); signErr == nil {
			req.Header.Set(internalauth.HeaderName, tok)
		}
	}

	resp, err := d.directClient.Do(req)
	if err != nil {
		logPortalSeam("BOUNDARY_FAULT", "portal.contact_email.direct_dispatch_failed", map[string]any{
			"submissionId":  payload.SubmissionID,
			"correlationId": payload.CorrelationID,
			"errorCode":     "direct_dispatch_failed",
		})
		return
	}
	_ = resp.Body.Close()
}
