CREATE TABLE IF NOT EXISTS "public"."contact_email_deliveries" (
	"submission_id" uuid PRIMARY KEY NOT NULL,
	"status" text NOT NULL,
	"delivery_mode" text NOT NULL,
	"attempt_count" integer DEFAULT 0 NOT NULL,
	"idempotency_key" text NOT NULL,
	"provider_message_id" text,
	"last_error_code" text,
	"draft_subject" text,
	"draft_paragraphs_json" jsonb,
	"lease_expires_at" timestamp with time zone,
	"sent_at" timestamp with time zone,
	"created_at" timestamp with time zone DEFAULT now() NOT NULL,
	"updated_at" timestamp with time zone DEFAULT now() NOT NULL,
	CONSTRAINT "contact_email_deliveries_submission_id_fk" FOREIGN KEY ("submission_id") REFERENCES "public"."contact_submissions"("id") ON DELETE CASCADE,
	CONSTRAINT "contact_email_deliveries_status_check" CHECK ("status" IN (
		'pending',
		'processing',
		'sending',
		'sent',
		'fallback_sent',
		'skipped_cap',
		'skipped_unconfigured',
		'failed'
	)),
	CONSTRAINT "contact_email_deliveries_delivery_mode_check" CHECK ("delivery_mode" IN (
		'pending',
		'ai',
		'fallback',
		'none'
	)),
	CONSTRAINT "contact_email_deliveries_attempt_count_check" CHECK ("attempt_count" >= 0),
	CONSTRAINT "contact_email_deliveries_draft_subject_length_check" CHECK ("draft_subject" IS NULL OR char_length("draft_subject") <= 120),
	CONSTRAINT "contact_email_deliveries_draft_paragraphs_length_check" CHECK ("draft_paragraphs_json" IS NULL OR char_length("draft_paragraphs_json"::text) <= 1400)
);
--> statement-breakpoint
CREATE INDEX IF NOT EXISTS "contact_email_deliveries_status_lease_idx"
	ON "public"."contact_email_deliveries"
	USING btree ("status", "lease_expires_at");
--> statement-breakpoint
REVOKE ALL ON TABLE "public"."contact_email_deliveries" FROM PUBLIC, "portal_app", "admin_app";
--> statement-breakpoint
GRANT INSERT ON TABLE "public"."contact_email_deliveries" TO "portal_app";
--> statement-breakpoint
GRANT SELECT (
	"submission_id",
	"status",
	"delivery_mode",
	"attempt_count",
	"idempotency_key",
	"provider_message_id",
	"last_error_code",
	"lease_expires_at",
	"sent_at",
	"created_at",
	"updated_at"
) ON TABLE "public"."contact_email_deliveries" TO "portal_app", "admin_app";
--> statement-breakpoint
GRANT UPDATE (
	"status",
	"last_error_code",
	"updated_at"
) ON TABLE "public"."contact_email_deliveries" TO "portal_app";
--> statement-breakpoint
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1
		FROM pg_policies
		WHERE schemaname = 'public'
			AND tablename = 'rate_limit_buckets'
			AND policyname = 'rate_limit_buckets_portal_select'
	) THEN
		CREATE POLICY "rate_limit_buckets_portal_select"
			ON "public"."rate_limit_buckets"
			FOR SELECT
			TO "portal_app"
			USING (
				"scope_key" LIKE 'session:%'
				OR "scope_key" LIKE 'contact:ip:%'
				OR "scope_key" LIKE 'analytics:ip:%'
				OR starts_with("scope_key", 'contact_email:ip:')
				OR starts_with("scope_key", 'contact_email:rcpt:')
				OR starts_with("scope_key", 'contact_email:day:')
			);
	ELSE
		ALTER POLICY "rate_limit_buckets_portal_select"
			ON "public"."rate_limit_buckets"
			TO "portal_app"
			USING (
				"scope_key" LIKE 'session:%'
				OR "scope_key" LIKE 'contact:ip:%'
				OR "scope_key" LIKE 'analytics:ip:%'
				OR starts_with("scope_key", 'contact_email:ip:')
				OR starts_with("scope_key", 'contact_email:rcpt:')
				OR starts_with("scope_key", 'contact_email:day:')
			);
	END IF;
END
$$;
--> statement-breakpoint
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1
		FROM pg_policies
		WHERE schemaname = 'public'
			AND tablename = 'rate_limit_buckets'
			AND policyname = 'rate_limit_buckets_portal_insert'
	) THEN
		CREATE POLICY "rate_limit_buckets_portal_insert"
			ON "public"."rate_limit_buckets"
			FOR INSERT
			TO "portal_app"
			WITH CHECK (
				"scope_key" LIKE 'contact:ip:%'
				OR "scope_key" LIKE 'analytics:ip:%'
				OR starts_with("scope_key", 'contact_email:ip:')
				OR starts_with("scope_key", 'contact_email:rcpt:')
				OR starts_with("scope_key", 'contact_email:day:')
			);
	ELSE
		ALTER POLICY "rate_limit_buckets_portal_insert"
			ON "public"."rate_limit_buckets"
			TO "portal_app"
			WITH CHECK (
				"scope_key" LIKE 'contact:ip:%'
				OR "scope_key" LIKE 'analytics:ip:%'
				OR starts_with("scope_key", 'contact_email:ip:')
				OR starts_with("scope_key", 'contact_email:rcpt:')
				OR starts_with("scope_key", 'contact_email:day:')
			);
	END IF;
END
$$;
--> statement-breakpoint
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1
		FROM pg_policies
		WHERE schemaname = 'public'
			AND tablename = 'rate_limit_buckets'
			AND policyname = 'rate_limit_buckets_portal_update'
	) THEN
		CREATE POLICY "rate_limit_buckets_portal_update"
			ON "public"."rate_limit_buckets"
			FOR UPDATE
			TO "portal_app"
			USING (
				"scope_key" LIKE 'contact:ip:%'
				OR "scope_key" LIKE 'analytics:ip:%'
				OR starts_with("scope_key", 'contact_email:ip:')
				OR starts_with("scope_key", 'contact_email:rcpt:')
				OR starts_with("scope_key", 'contact_email:day:')
			)
			WITH CHECK (
				"scope_key" LIKE 'contact:ip:%'
				OR "scope_key" LIKE 'analytics:ip:%'
				OR starts_with("scope_key", 'contact_email:ip:')
				OR starts_with("scope_key", 'contact_email:rcpt:')
				OR starts_with("scope_key", 'contact_email:day:')
			);
	ELSE
		ALTER POLICY "rate_limit_buckets_portal_update"
			ON "public"."rate_limit_buckets"
			TO "portal_app"
			USING (
				"scope_key" LIKE 'contact:ip:%'
				OR "scope_key" LIKE 'analytics:ip:%'
				OR starts_with("scope_key", 'contact_email:ip:')
				OR starts_with("scope_key", 'contact_email:rcpt:')
				OR starts_with("scope_key", 'contact_email:day:')
			)
			WITH CHECK (
				"scope_key" LIKE 'contact:ip:%'
				OR "scope_key" LIKE 'analytics:ip:%'
				OR starts_with("scope_key", 'contact_email:ip:')
				OR starts_with("scope_key", 'contact_email:rcpt:')
				OR starts_with("scope_key", 'contact_email:day:')
			);
	END IF;
END
$$;
