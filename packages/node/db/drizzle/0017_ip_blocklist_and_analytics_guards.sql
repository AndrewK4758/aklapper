-- Adds ip_blocklist table for app-layer IP/CIDR blocking, adds has_client_events
-- to analytics_sessions for JS-verified vs SSR-only separation, flags existing
-- UNMANAGED LTD contact-spam bot sessions as is_bot=true, seeds 80.94.95.0/24,
-- and grants least-privilege access to portal_app and admin_app.

CREATE TABLE IF NOT EXISTS "public"."ip_blocklist" (
	"id" serial PRIMARY KEY NOT NULL,
	"cidr" cidr NOT NULL,
	"reason" text NOT NULL,
	"source" text DEFAULT 'manual' NOT NULL,
	"created_by" text,
	"expires_at" timestamp with time zone,
	"hit_count" integer DEFAULT 0 NOT NULL,
	"last_hit_at" timestamp with time zone,
	"created_at" timestamp with time zone DEFAULT now() NOT NULL,
	"updated_at" timestamp with time zone DEFAULT now() NOT NULL,
	CONSTRAINT "ip_blocklist_cidr_unique" UNIQUE("cidr")
);
--> statement-breakpoint
CREATE INDEX IF NOT EXISTS "ip_blocklist_cidr_gist_idx"
	ON "public"."ip_blocklist" USING gist ("cidr" inet_ops);
--> statement-breakpoint
CREATE INDEX IF NOT EXISTS "ip_blocklist_expires_at_idx"
	ON "public"."ip_blocklist" ("expires_at")
	WHERE "expires_at" IS NOT NULL;
--> statement-breakpoint
ALTER TABLE "public"."analytics_sessions"
	ADD COLUMN IF NOT EXISTS "has_client_events" boolean DEFAULT false NOT NULL;
--> statement-breakpoint
CREATE INDEX IF NOT EXISTS "analytics_sessions_app_bot_client_started_idx"
	ON "public"."analytics_sessions" ("app", "is_bot", "has_client_events", "started_at" DESC);
--> statement-breakpoint
-- Backfill has_client_events for sessions that have any non-SSR event
UPDATE "public"."analytics_sessions" s
SET "has_client_events" = true
WHERE s."has_client_events" = false
	AND EXISTS (
		SELECT 1
		FROM "public"."analytics_events" e
		WHERE e."session_id" = s."session_id"
			AND (
				e."type" <> 'page_view'
				OR COALESCE(e."metadata_json"->>'navigation', '') <> 'ssr'
			)
	);
--> statement-breakpoint
-- Reversible historical cleanup: flag existing UNMANAGED LTD automated spam sessions as bots
UPDATE "public"."analytics_sessions"
SET "is_bot" = true
WHERE "app" = 'portal'
	AND "is_bot" = false
	AND UPPER(COALESCE("asn_org", '')) LIKE '%UNMANAGED%';
--> statement-breakpoint
-- Seed permanent CIDR block for 80.94.95.0/24 (80.94.95.173 UNMANAGED LTD contact-spam bot)
INSERT INTO "public"."ip_blocklist" ("cidr", "reason", "source", "created_by")
VALUES (
	'80.94.95.0/24'::cidr,
	'Automated contact-form spam loop (80.94.95.173 / UNMANAGED LTD)',
	'seed',
	'system'
)
ON CONFLICT ("cidr") DO NOTHING;
--> statement-breakpoint
-- Least-privilege grants for portal_app and admin_app (guarded by role existence)
DO $$
BEGIN
	IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'portal_app') THEN
		GRANT SELECT, INSERT ON TABLE "public"."ip_blocklist" TO "portal_app";
		GRANT UPDATE ("hit_count", "last_hit_at", "expires_at", "updated_at") ON TABLE "public"."ip_blocklist" TO "portal_app";
		GRANT USAGE, SELECT ON SEQUENCE "public"."ip_blocklist_id_seq" TO "portal_app";
	END IF;
	IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'admin_app') THEN
		GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE "public"."ip_blocklist" TO "admin_app";
		GRANT USAGE, SELECT ON SEQUENCE "public"."ip_blocklist_id_seq" TO "admin_app";
		GRANT UPDATE ("is_bot") ON TABLE "public"."analytics_sessions" TO "admin_app";
	END IF;
END
$$;
--> statement-breakpoint
-- Widen rate_limit_buckets portal_app RLS policies for ssr:ip:* and contact:abuse:ip:*
DO $$
BEGIN
	IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'portal_app') THEN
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
					OR starts_with("scope_key", 'ssr:ip:')
					OR starts_with("scope_key", 'contact:abuse:ip:')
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
					OR starts_with("scope_key", 'ssr:ip:')
					OR starts_with("scope_key", 'contact:abuse:ip:')
				);
		END IF;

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
					OR starts_with("scope_key", 'ssr:ip:')
					OR starts_with("scope_key", 'contact:abuse:ip:')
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
					OR starts_with("scope_key", 'ssr:ip:')
					OR starts_with("scope_key", 'contact:abuse:ip:')
				);
		END IF;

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
					OR starts_with("scope_key", 'ssr:ip:')
					OR starts_with("scope_key", 'contact:abuse:ip:')
				)
				WITH CHECK (
					"scope_key" LIKE 'contact:ip:%'
					OR "scope_key" LIKE 'analytics:ip:%'
					OR starts_with("scope_key", 'contact_email:ip:')
					OR starts_with("scope_key", 'contact_email:rcpt:')
					OR starts_with("scope_key", 'contact_email:day:')
					OR starts_with("scope_key", 'contact:global:')
					OR starts_with("scope_key", 'contact:nonce:')
					OR starts_with("scope_key", 'ssr:ip:')
					OR starts_with("scope_key", 'contact:abuse:ip:')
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
					OR starts_with("scope_key", 'ssr:ip:')
					OR starts_with("scope_key", 'contact:abuse:ip:')
				)
				WITH CHECK (
					"scope_key" LIKE 'contact:ip:%'
					OR "scope_key" LIKE 'analytics:ip:%'
					OR starts_with("scope_key", 'contact_email:ip:')
					OR starts_with("scope_key", 'contact_email:rcpt:')
					OR starts_with("scope_key", 'contact_email:day:')
					OR starts_with("scope_key", 'contact:global:')
					OR starts_with("scope_key", 'contact:nonce:')
					OR starts_with("scope_key", 'ssr:ip:')
					OR starts_with("scope_key", 'contact:abuse:ip:')
				);
		END IF;
	END IF;
END
$$;
