-- Widens rate_limit_buckets portal_app RLS so portal-api can maintain the site-wide contact
-- circuit breaker (contact:global:*) and single-use contact form nonces (contact:nonce:*).
-- Idempotent: each block creates the policy when absent and otherwise alters it in place.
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
				OR starts_with("scope_key", 'contact:global:')
				OR starts_with("scope_key", 'contact:nonce:')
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
				OR starts_with("scope_key", 'contact:global:')
				OR starts_with("scope_key", 'contact:nonce:')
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
				OR starts_with("scope_key", 'contact:global:')
				OR starts_with("scope_key", 'contact:nonce:')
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
				OR starts_with("scope_key", 'contact:global:')
				OR starts_with("scope_key", 'contact:nonce:')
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
END
$$;
