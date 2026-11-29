import { sql } from 'drizzle-orm';
import {
  check,
  foreignKey,
  index,
  integer,
  jsonb,
  pgTable,
  text,
  timestamp,
  uuid,
} from 'drizzle-orm/pg-core';

import { contactSubmissions } from './schema.ts';

export type ContactEmailDeliveryStatus =
  | 'pending'
  | 'processing'
  | 'sending'
  | 'sent'
  | 'fallback_sent'
  | 'skipped_cap'
  | 'skipped_unconfigured'
  | 'failed';

export type ContactEmailDeliveryMode = 'pending' | 'ai' | 'fallback' | 'none';

export type ContactOwnerNotifyStatus =
  | 'pending'
  | 'processing'
  | 'sent'
  | 'skipped_cap'
  | 'skipped_unconfigured'
  | 'failed';

export const contactEmailDeliveries = pgTable(
  'contact_email_deliveries',
  {
    submissionId: uuid('submission_id').primaryKey(),
    status: text('status').$type<ContactEmailDeliveryStatus>().notNull(),
    deliveryMode: text('delivery_mode').$type<ContactEmailDeliveryMode>().notNull(),
    attemptCount: integer('attempt_count').notNull().default(0),
    idempotencyKey: text('idempotency_key').notNull(),
    providerMessageId: text('provider_message_id'),
    lastErrorCode: text('last_error_code'),
    draftSubject: text('draft_subject'),
    draftParagraphsJson: jsonb('draft_paragraphs_json').$type<string[] | null>(),
    leaseExpiresAt: timestamp('lease_expires_at', { withTimezone: true }),
    sentAt: timestamp('sent_at', { withTimezone: true }),
    ownerNotifyStatus: text('owner_notify_status')
      .$type<ContactOwnerNotifyStatus>()
      .notNull()
      .default('pending'),
    ownerNotifyAttemptCount: integer('owner_notify_attempt_count').notNull().default(0),
    ownerNotifyProviderMessageId: text('owner_notify_provider_message_id'),
    ownerNotifyLastErrorCode: text('owner_notify_last_error_code'),
    ownerNotifyLeaseExpiresAt: timestamp('owner_notify_lease_expires_at', { withTimezone: true }),
    ownerNotifySentAt: timestamp('owner_notify_sent_at', { withTimezone: true }),
    createdAt: timestamp('created_at', { withTimezone: true }).notNull().defaultNow(),
    updatedAt: timestamp('updated_at', { withTimezone: true }).notNull().defaultNow(),
  },
  table => [
    foreignKey({
      name: 'contact_email_deliveries_submission_id_fk',
      columns: [table.submissionId],
      foreignColumns: [contactSubmissions.id],
    }).onDelete('cascade'),
    check(
      'contact_email_deliveries_status_check',
      sql`${table.status} IN ('pending', 'processing', 'sending', 'sent', 'fallback_sent', 'skipped_cap', 'skipped_unconfigured', 'failed')`,
    ),
    check(
      'contact_email_deliveries_delivery_mode_check',
      sql`${table.deliveryMode} IN ('pending', 'ai', 'fallback', 'none')`,
    ),
    check('contact_email_deliveries_attempt_count_check', sql`${table.attemptCount} >= 0`),
    check(
      'contact_email_deliveries_draft_subject_length_check',
      sql`${table.draftSubject} IS NULL OR char_length(${table.draftSubject}) <= 120`,
    ),
    check(
      'contact_email_deliveries_draft_paragraphs_length_check',
      sql`${table.draftParagraphsJson} IS NULL OR char_length(${table.draftParagraphsJson}::text) <= 1400`,
    ),
    check(
      'contact_email_deliveries_owner_notify_status_check',
      sql`${table.ownerNotifyStatus} IN ('pending', 'processing', 'sent', 'skipped_cap', 'skipped_unconfigured', 'failed')`,
    ),
    check(
      'contact_email_deliveries_owner_notify_attempt_count_check',
      sql`${table.ownerNotifyAttemptCount} >= 0`,
    ),
    index('contact_email_deliveries_status_lease_idx').on(table.status, table.leaseExpiresAt),
    index('contact_email_deliveries_owner_status_lease_idx').on(
      table.ownerNotifyStatus,
      table.ownerNotifyLeaseExpiresAt,
    ),
    index('contact_email_deliveries_updated_at_submission_id_idx').on(
      table.updatedAt,
      table.submissionId,
    ),
  ],
);
