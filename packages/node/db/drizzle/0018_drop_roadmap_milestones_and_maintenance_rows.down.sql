-- Structural rollback for Stage 2 contraction migration 0018.
-- Recreates roadmap_milestones with 0011/0012 least-privilege deny posture preserved and
-- restores maintenanceModeDefault=false on portal-chrome. Pruned dormant portal-maintenance and
-- kind='roadmap' content rows are Stage 2 removals recoverable from PostgreSQL backups/PITR.
CREATE TABLE IF NOT EXISTS "roadmap_milestones" (
  "slug" text PRIMARY KEY NOT NULL,
  "status" text NOT NULL,
  "label" text NOT NULL,
  "sort_order" integer DEFAULT 0 NOT NULL,
  "enabled" boolean DEFAULT true NOT NULL
);
--> statement-breakpoint
REVOKE ALL ON TABLE "public"."roadmap_milestones" FROM PUBLIC;
--> statement-breakpoint
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'portal_app') THEN
    REVOKE ALL ON TABLE "public"."roadmap_milestones" FROM "portal_app";
  END IF;
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'admin_app') THEN
    REVOKE ALL ON TABLE "public"."roadmap_milestones" FROM "admin_app";
  END IF;
END $$;
--> statement-breakpoint
UPDATE "site_content"
SET
  "metadata_json" = jsonb_set("metadata_json", '{maintenanceModeDefault}', 'false'::jsonb, true),
  "updated_at" = now()
WHERE "key" = 'portal-chrome'
  AND jsonb_typeof("metadata_json") = 'object'
  AND NOT ("metadata_json" ? 'maintenanceModeDefault');
