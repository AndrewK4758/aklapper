import type { IpBlockRule } from '@aklapper/core';
import { href, useFetcher } from 'react-router';

import styles from './AdminAnalyticsPage.module.css';

export interface AdminAnalyticsIpBlocklistProps {
  readonly blocks: readonly IpBlockRule[];
}

interface BlocklistActionResponse {
  readonly ok?: boolean;
  readonly error?: string;
}

function formatShortDate(iso: string | null): string {
  if (!iso) return 'Permanent';
  return `${iso.slice(0, 10)} ${iso.slice(11, 16)} UTC`;
}

export function AdminAnalyticsIpBlocklist({ blocks }: AdminAnalyticsIpBlocklistProps) {
  const addFetcher = useFetcher<BlocklistActionResponse>();
  const deleteFetcher = useFetcher<BlocklistActionResponse>();
  const errorMessage = addFetcher.data?.error ?? deleteFetcher.data?.error ?? null;

  return (
    <section className={styles.tableCard} data-testid='analytics-ip-blocklist'>
      <div className={styles.headerRow}>
        <h2 className={styles.sectionTitle}>IP / CIDR Blocklist (Portal Edge Guard)</h2>
        <span className={styles.metricLabel}>
          {blocks.length} rule{blocks.length === 1 ? '' : 's'}
        </span>
      </div>

      {errorMessage ? (
        <p role='alert' className={styles.alertBanner}>
          {errorMessage}
        </p>
      ) : null}

      <addFetcher.Form method='post' action={href('/analytics')} className={styles.blocklistForm}>
        <input type='hidden' name='intent' value='upsert_ip_block' />
        <input
          type='text'
          name='cidr'
          required
          placeholder='IP or CIDR (e.g. 80.94.95.0/24)'
          aria-label='IP address or CIDR block'
          className={styles.searchInput}
        />
        <input
          type='text'
          name='reason'
          required
          placeholder='Reason (e.g. Contact form spam bot)'
          aria-label='Block reason'
          className={styles.searchInput}
        />
        <select
          name='ttlHours'
          defaultValue='0'
          aria-label='Block duration'
          className={styles.selectInput}
        >
          <option value='0'>Permanent</option>
          <option value='24'>24 hours</option>
          <option value='168'>7 days</option>
          <option value='720'>30 days</option>
        </select>
        <button
          type='submit'
          className={styles.inlineActionButton}
          disabled={addFetcher.state !== 'idle'}
        >
          {addFetcher.state !== 'idle' ? 'Blocking...' : 'Add Block'}
        </button>
      </addFetcher.Form>

      {blocks.length === 0 ? (
        <p className={styles.emptyNote}>No IP or CIDR block rules configured.</p>
      ) : (
        <table className={styles.dataTable}>
          <thead>
            <tr>
              <th>CIDR</th>
              <th>Reason</th>
              <th>Source</th>
              <th className={styles.numericCell}>Hits</th>
              <th>Expires</th>
              <th>Action</th>
            </tr>
          </thead>
          <tbody>
            {blocks.map(rule => (
              <tr key={rule.id}>
                <td className={styles.monoCell}>{rule.cidr}</td>
                <td>{rule.reason}</td>
                <td>{rule.source}</td>
                <td className={styles.numericCell}>{rule.hitCount}</td>
                <td>{formatShortDate(rule.expiresAt)}</td>
                <td>
                  <deleteFetcher.Form method='post' action={href('/analytics')}>
                    <input type='hidden' name='intent' value='delete_ip_block' />
                    <input type='hidden' name='id' value={String(rule.id)} />
                    <button
                      type='submit'
                      className={styles.inlineDangerButton}
                      aria-label={`Remove IP block ${rule.cidr}`}
                      disabled={deleteFetcher.state !== 'idle'}
                    >
                      Remove
                    </button>
                  </deleteFetcher.Form>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </section>
  );
}
