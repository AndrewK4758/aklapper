DO $$
BEGIN
	IF EXISTS (
		SELECT 1
		FROM pg_policies
		WHERE schemaname = 'public'
			AND tablename = 'rate_limit_buckets'
			AND policyname = 'rate_limit_buckets_portal_select'
	) THEN
		ALTER POLICY "rate_limit_buckets_portal_select"
			ON "public"."rate_limit_buckets"
			TO "portal_app"
			USING (
				"scope_key" LIKE 'session:%'
				OR "scope_key" LIKE 'contact:ip:%'
				OR "scope_key" LIKE 'analytics:ip:%'
			);
	END IF;
END
$$;
--> statement-breakpoint
DO $$
BEGIN
	IF EXISTS (
		SELECT 1
		FROM pg_policies
		WHERE schemaname = 'public'
			AND tablename = 'rate_limit_buckets'
			AND policyname = 'rate_limit_buckets_portal_insert'
	) THEN
		ALTER POLICY "rate_limit_buckets_portal_insert"
			ON "public"."rate_limit_buckets"
			TO "portal_app"
			WITH CHECK (
				"scope_key" LIKE 'contact:ip:%'
				OR "scope_key" LIKE 'analytics:ip:%'
			);
	END IF;
END
$$;
--> statement-breakpoint
DO $$
BEGIN
	IF EXISTS (
		SELECT 1
		FROM pg_policies
		WHERE schemaname = 'public'
			AND tablename = 'rate_limit_buckets'
			AND policyname = 'rate_limit_buckets_portal_update'
	) THEN
		ALTER POLICY "rate_limit_buckets_portal_update"
			ON "public"."rate_limit_buckets"
			TO "portal_app"
			USING (
				"scope_key" LIKE 'contact:ip:%'
				OR "scope_key" LIKE 'analytics:ip:%'
			)
			WITH CHECK (
				"scope_key" LIKE 'contact:ip:%'
				OR "scope_key" LIKE 'analytics:ip:%'
			);
	END IF;
END
$$;
--> statement-breakpoint
DO $$
BEGIN
	IF to_regclass('public.contact_email_deliveries') IS NOT NULL THEN
		IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'portal_app') THEN
			EXECUTE 'REVOKE ALL ON TABLE "public"."contact_email_deliveries" FROM "portal_app"';
		END IF;
		IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'admin_app') THEN
			EXECUTE 'REVOKE ALL ON TABLE "public"."contact_email_deliveries" FROM "admin_app"';
		END IF;
	END IF;
END
$$;
--> statement-breakpoint
DROP INDEX IF EXISTS "public"."contact_email_deliveries_status_lease_idx";
--> statement-breakpoint
DROP TABLE IF EXISTS "public"."contact_email_deliveries";
