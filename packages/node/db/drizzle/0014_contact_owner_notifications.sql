ALTER TABLE "public"."contact_email_deliveries"
	ADD COLUMN IF NOT EXISTS "owner_notify_status" text DEFAULT 'pending' NOT NULL,
	ADD COLUMN IF NOT EXISTS "owner_notify_attempt_count" integer DEFAULT 0 NOT NULL,
	ADD COLUMN IF NOT EXISTS "owner_notify_provider_message_id" text,
	ADD COLUMN IF NOT EXISTS "owner_notify_last_error_code" text,
	ADD COLUMN IF NOT EXISTS "owner_notify_lease_expires_at" timestamp with time zone,
	ADD COLUMN IF NOT EXISTS "owner_notify_sent_at" timestamp with time zone;
--> statement-breakpoint
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1
		FROM pg_constraint
		WHERE conname = 'contact_email_deliveries_owner_notify_status_check'
			AND conrelid = 'public.contact_email_deliveries'::regclass
	) THEN
		ALTER TABLE "public"."contact_email_deliveries"
			ADD CONSTRAINT "contact_email_deliveries_owner_notify_status_check" CHECK ("owner_notify_status" IN (
				'pending',
				'processing',
				'sent',
				'skipped_cap',
				'skipped_unconfigured',
				'failed'
			));
	END IF;
END
$$;
--> statement-breakpoint
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1
		FROM pg_constraint
		WHERE conname = 'contact_email_deliveries_owner_notify_attempt_count_check'
			AND conrelid = 'public.contact_email_deliveries'::regclass
	) THEN
		ALTER TABLE "public"."contact_email_deliveries"
			ADD CONSTRAINT "contact_email_deliveries_owner_notify_attempt_count_check" CHECK ("owner_notify_attempt_count" >= 0);
	END IF;
END
$$;
--> statement-breakpoint
CREATE INDEX IF NOT EXISTS "contact_email_deliveries_owner_status_lease_idx"
	ON "public"."contact_email_deliveries"
	USING btree ("owner_notify_status", "owner_notify_lease_expires_at");
--> statement-breakpoint
GRANT SELECT (
	"owner_notify_status",
	"owner_notify_attempt_count",
	"owner_notify_provider_message_id",
	"owner_notify_last_error_code",
	"owner_notify_lease_expires_at",
	"owner_notify_sent_at"
) ON TABLE "public"."contact_email_deliveries" TO "portal_app", "admin_app";
--> statement-breakpoint
GRANT UPDATE (
	"owner_notify_status",
	"owner_notify_last_error_code"
) ON TABLE "public"."contact_email_deliveries" TO "portal_app";
