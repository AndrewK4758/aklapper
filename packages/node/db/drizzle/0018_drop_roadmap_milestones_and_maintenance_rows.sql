DROP TABLE IF EXISTS "roadmap_milestones";
--> statement-breakpoint
DELETE FROM "terminal_commands"
WHERE "kind" = 'roadmap'
   OR "profile_slug" = 'portal-maintenance';
--> statement-breakpoint
DELETE FROM "terminal_profiles"
WHERE "slug" = 'portal-maintenance';
--> statement-breakpoint
DELETE FROM "site_content"
WHERE "key" = 'portal-maintenance';
--> statement-breakpoint
UPDATE "site_content"
SET
  "metadata_json" = "metadata_json" - 'maintenanceModeDefault',
  "updated_at" = now()
WHERE "key" = 'portal-chrome'
  AND jsonb_typeof("metadata_json") = 'object'
  AND "metadata_json" ? 'maintenanceModeDefault';
