import type { AdminInboxItem } from '@aklapper/core';
import { OscStatusBadge, SelectionCheckbox } from '@aklapper/ui';

import { DELIVERY_BADGE_BY_STATUS } from './InboxEmailDeliveryStrip';

import styles from './AdminInboxPage.module.css';

export interface InboxSubmissionRowProps {
  readonly item: AdminInboxItem;
  readonly isSelected: boolean;
  readonly isChecked: boolean;
  readonly onToggle: (id: string, checked: boolean) => void;
  readonly onSelect: (id: string) => void;
}

export function InboxSubmissionRow({
  item,
  isSelected,
  isChecked,
  onToggle,
  onSelect,
}: InboxSubmissionRowProps) {
  return (
    <div className={styles.itemRow} data-checked={isChecked ? 'true' : 'false'}>
      <SelectionCheckbox
        aria-label={`Select submission from ${item.name}`}
        checked={isChecked}
        onCheckedChange={checked => {
          onToggle(item.id, checked);
        }}
      />
      <button
        type='button'
        aria-pressed={isSelected}
        data-selected={isSelected ? 'true' : 'false'}
        className={styles.itemButton}
        onClick={() => {
          onSelect(item.id);
        }}
      >
        <div className={styles.itemHeader}>
          <strong>{item.name}</strong>
          <div className={styles.itemBadges}>
            {item.emailDelivery ? (
              <OscStatusBadge
                source='mail'
                state={DELIVERY_BADGE_BY_STATUS[item.emailDelivery.status].state}
                label={DELIVERY_BADGE_BY_STATUS[item.emailDelivery.status].label}
              />
            ) : null}
            {item.attachmentName ? (
              <OscStatusBadge source='file' state='ready' label='Attachment' />
            ) : null}
          </div>
        </div>
        <span className={styles.itemSub}>{item.email}</span>
        <span className={styles.itemSnippet}>{item.message}</span>
      </button>
    </div>
  );
}
