import type { ActionErrorMetadata } from '@aklapper/core';
import { ActionFeedbackBanner } from '@aklapper/ui';
import { type SyntheticEvent, useId, useRef, useState } from 'react';

import styles from './PricingFollowUpCard.module.css';

export interface PricingFollowUpCardProps {
  readonly conversationId?: string;
  readonly formToken?: string;
  readonly onRefreshFormToken?: () => Promise<void> | void;
}

type SubmitState =
  | { readonly kind: 'idle' }
  | { readonly kind: 'submitting' }
  | { readonly kind: 'sent'; readonly message: string }
  | ({ readonly kind: 'error'; readonly message: string } & ActionErrorMetadata);

interface PricingFollowUpApiError extends ActionErrorMetadata {
  readonly message?: string;
  readonly fieldErrors?: Readonly<Record<string, readonly string[] | undefined>>;
}

interface PricingFollowUpApiSuccess {
  readonly ok?: boolean;
  readonly status?: string;
}

export function PricingFollowUpCard({
  conversationId,
  formToken,
  onRefreshFormToken,
}: PricingFollowUpCardProps) {
  const emailId = useId();
  const submittingRef = useRef(false);
  const [email, setEmail] = useState('');
  const [name, setName] = useState('');
  const [companyUrl, setCompanyUrl] = useState('');
  const [state, setState] = useState<SubmitState>({ kind: 'idle' });

  async function refreshTokenSafely(): Promise<void> {
    if (!onRefreshFormToken) return;
    try {
      await onRefreshFormToken();
    } catch {
      // Non-fatal: caller retains existing UI feedback if refresh fails.
    }
  }

  async function handleSubmit(event: SyntheticEvent<HTMLFormElement, SubmitEvent>): Promise<void> {
    event.preventDefault();
    if (submittingRef.current || state.kind === 'submitting') {
      return;
    }
    const trimmedEmail = email.trim();
    if (!trimmedEmail) {
      setState({ kind: 'error', message: 'Please enter an email address.' });
      return;
    }

    submittingRef.current = true;
    setState({ kind: 'submitting' });
    try {
      const response = await fetch('/api/pricing-followup', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          email: trimmedEmail,
          name: name.trim() || undefined,
          conversationId,
          companyUrl: companyUrl || undefined,
          formToken: formToken || undefined,
        }),
      });

      if (response.ok) {
        const data = (await response.json().catch(() => ({}))) as PricingFollowUpApiSuccess;
        const message =
          data.status === 'skipped_unconfigured'
            ? 'Email delivery is currently in preview mode. You can open or download the pricing guide using the links above.'
            : 'Pricing guide PDF sent. Check your inbox shortly.';
        await refreshTokenSafely();
        setState({ kind: 'sent', message });
        return;
      }

      const errPayload = (await response.json().catch(() => ({}))) as PricingFollowUpApiError;
      const errMessage =
        errPayload.message ??
        (response.status === 429
          ? 'A pricing guide was recently sent to this address. Please check your inbox.'
          : 'Unable to send the pricing guide right now.');
      const hasEmailFieldError =
        Array.isArray(errPayload.fieldErrors?.['email']) &&
        errPayload.fieldErrors['email'].length > 0;
      if (!(response.status === 400 && hasEmailFieldError)) {
        await refreshTokenSafely();
      }
      setState({
        kind: 'error',
        message: errMessage,
        code: errPayload.code,
        action: errPayload.action,
        correlationId: errPayload.correlationId,
      });
    } catch {
      await refreshTokenSafely();
      setState({
        kind: 'error',
        message: 'Network error while sending the pricing guide. Try the direct links above.',
      });
    } finally {
      submittingRef.current = false;
    }
  }

  return (
    <section
      className={styles.card}
      aria-label='Engineering Pricing Guide Follow-Up'
      data-testid='pricing-followup-card'
    >
      <div className={styles.header}>
        <h3 className={styles.title}>Engineering Pricing Guide</h3>
        <div className={styles.links}>
          <a
            className={styles.link}
            href='/pricing-guide'
            target='_blank'
            rel='noopener noreferrer'
          >
            View Web Guide
          </a>
          <a
            className={styles.link}
            href='/pricing-guide.pdf'
            target='_blank'
            rel='noopener noreferrer'
          >
            Download PDF
          </a>
        </div>
      </div>

      <p className={styles.description}>
        Want a copy of the Solar Forge pricing guide PDF emailed to you? Enter your email below.
      </p>

      {state.kind === 'sent' ? (
        <output className={styles.feedbackSuccess} data-testid='pricing-followup-success'>
          {state.message}
        </output>
      ) : (
        <form className={styles.form} onSubmit={e => void handleSubmit(e)} noValidate>
          <input type='hidden' name='formToken' value={formToken ?? ''} readOnly />
          <input
            type='text'
            name='companyUrl'
            className={styles.auxiliaryField}
            tabIndex={-1}
            autoComplete='off'
            aria-hidden='true'
            value={companyUrl}
            onChange={e => setCompanyUrl(e.target.value)}
          />
          <input
            id={emailId}
            className={styles.input}
            type='email'
            name='email'
            aria-label='Email address for pricing guide'
            placeholder='you@company.com'
            autoComplete='email'
            required
            value={email}
            disabled={state.kind === 'submitting'}
            onChange={e => setEmail(e.target.value)}
          />
          <input
            className={styles.input}
            type='text'
            name='name'
            aria-label='Your name (optional)'
            placeholder='Name (optional)'
            autoComplete='name'
            value={name}
            disabled={state.kind === 'submitting'}
            onChange={e => setName(e.target.value)}
          />
          <button className={styles.button} type='submit' disabled={state.kind === 'submitting'}>
            {state.kind === 'submitting' ? 'Sending...' : 'Email PDF Guide'}
          </button>
        </form>
      )}

      {state.kind === 'error' ? (
        <ActionFeedbackBanner
          ok={false}
          testId='pricing-followup-error'
          message={state.message}
          action={state.action}
          code={state.code}
          correlationId={state.correlationId}
        />
      ) : null}
    </section>
  );
}
