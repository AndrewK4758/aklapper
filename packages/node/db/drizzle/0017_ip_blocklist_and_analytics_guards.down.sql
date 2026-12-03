-- Down migration for 0017_ip_blocklist_and_analytics_guards.sql

DO $$
BEGIN
	IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'portal_app') THEN
		IF EXISTS (
			SELECT 1 FROM pg_policies
			WHERE schemaname = 'public' AND tablename = 'rate_limit_buckets' AND policyname = 'rate_limit_buckets_portal_select'
		) THEN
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
					OR starts_with("scope_key", 'contact:global:')
					OR starts_with("scope_key", 'contact:nonce:')
				);
		END IF;
		IF EXISTS (
			SELECT 1 FROM pg_policies
			WHERE schemaname = 'public' AND tablename = 'rate_limit_buckets' AND policyname = 'rate_limit_buckets_portal_insert'
		) THEN
			ALTER POLICY "rate_limit_buckets_portal_insert"
				ON "public"."rate_limit_buckets"
				TO "portal_app"
				WITH CHECK (
					"scope_key" LIKE 'contact:ip:%'
					OR "scope_key" LIKE 'analytics:ip:%'
					OR starts_with("scope_key", 'contact_email:ip:')
					OR starts_with("scope_key", 'contact_email:rcpt:')
					OR starts_with("scope_key", 'contact_email:day:')
					OR starts_with("scope_key", 'contact:global:')
					OR starts_with("scope_key", 'contact:nonce:')
				);
		END IF;
		IF EXISTS (
			SELECT 1 FROM pg_policies
			WHERE schemaname = 'public' AND tablename = 'rate_limit_buckets' AND policyname = 'rate_limit_buckets_portal_update'
		) THEN
			ALTER POLICY "rate_limit_buckets_portal_update"
				ON "public"."rate_limit_buckets"
				TO "portal_app"
				USING (
					"scope_key" LIKE 'contact:ip:%'
					OR "scope_key" LIKE 'analytics:ip:%'
					OR starts_with("scope_key", 'contact_email:ip:')
					OR starts_with("scope_key", 'contact_email:rcpt:')
					OR starts_with("scope_key", 'contact_email:day:')
					OR starts_with("scope_key", 'contact:global:')
					OR starts_with("scope_key", 'contact:nonce:')
				)
				WITH CHECK (
					"scope_key" LIKE 'contact:ip:%'
					OR "scope_key" LIKE 'analytics:ip:%'
					OR starts_with("scope_key", 'contact_email:ip:')
					OR starts_with("scope_key", 'contact_email:rcpt:')
					OR starts_with("scope_key", 'contact_email:day:')
					OR starts_with("scope_key", 'contact:global:')
					OR starts_with("scope_key", 'contact:nonce:')
				);
		END IF;
	END IF;
END
$$;
--> statement-breakpoint
DROP INDEX IF EXISTS "public"."analytics_sessions_app_bot_client_started_idx";
--> statement-breakpoint
ALTER TABLE "public"."analytics_sessions" DROP COLUMN IF EXISTS "has_client_events";
--> statement-breakpoint
DROP TABLE IF EXISTS "public"."ip_blocklist";
