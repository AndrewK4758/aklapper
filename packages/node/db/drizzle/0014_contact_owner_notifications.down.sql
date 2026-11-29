DROP INDEX IF EXISTS "public"."contact_email_deliveries_owner_status_lease_idx";
--> statement-breakpoint
DO $$
BEGIN
	IF to_regclass('public.contact_email_deliveries') IS NOT NULL THEN
		ALTER TABLE "public"."contact_email_deliveries"
			DROP CONSTRAINT IF EXISTS "contact_email_deliveries_owner_notify_status_check",
			DROP CONSTRAINT IF EXISTS "contact_email_deliveries_owner_notify_attempt_count_check",
			DROP COLUMN IF EXISTS "owner_notify_sent_at",
			DROP COLUMN IF EXISTS "owner_notify_lease_expires_at",
			DROP COLUMN IF EXISTS "owner_notify_last_error_code",
			DROP COLUMN IF EXISTS "owner_notify_provider_message_id",
			DROP COLUMN IF EXISTS "owner_notify_attempt_count",
			DROP COLUMN IF EXISTS "owner_notify_status";
	END IF;
END
$$;
