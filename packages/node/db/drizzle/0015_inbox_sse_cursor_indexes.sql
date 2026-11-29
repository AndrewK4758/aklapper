CREATE INDEX IF NOT EXISTS "contact_submissions_created_at_id_idx"
	ON "public"."contact_submissions"
	USING btree ("created_at", "id");
--> statement-breakpoint
CREATE INDEX IF NOT EXISTS "contact_email_deliveries_updated_at_submission_id_idx"
	ON "public"."contact_email_deliveries"
	USING btree ("updated_at", "submission_id");
