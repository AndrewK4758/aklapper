import type { PortalAboutContent } from './about.ts';
import type { AgensiCatalogMeta, AgensiSkill } from './agensi.ts';
import type { AskServiceStatus } from './ask.ts';
import type { AuthSession, QuotaStatus } from './auth.ts';
import type { CareerDossier } from './career-dossiers.ts';
import type { FormDefinition } from './forms.ts';
import type {
  AdminChromeContent,
  AdminHomeContent,
  CadencePreset,
  CadenceRunResult,
  DocumentSeoRuntimeConfig,
  MenuItem,
  PortalAgensiContent,
  PortalAskContent,
  PortalCadenceContent,
  PortalChromeContent,
  PortalContactContent,
  PortalHomeContent,
} from './portal.ts';
import type { TerminalProfileData } from './terminal.ts';

export interface PortalRootLoaderData {
  chrome: PortalChromeContent;
  terminal?: TerminalProfileData;
  homeContent?: PortalHomeContent;
  contactForm?: FormDefinition;
  runtimeSeo?: DocumentSeoRuntimeConfig;
  formToken?: string;
}

export interface PortalHomeLoaderData {
  content: PortalHomeContent;
  terminal: TerminalProfileData;
  contactForm: FormDefinition;
  formToken?: string;
}

export interface PortalAboutLoaderData {
  content: PortalAboutContent;
  dossiers: readonly CareerDossier[];
  brandContactEmail?: string;
}

export interface PortalAgensiLoaderData {
  content: PortalAgensiContent;
  skills: readonly AgensiSkill[];
  catalogMeta?: AgensiCatalogMeta;
}

export interface PortalAskLoaderData {
  content: PortalAskContent;
  quota: QuotaStatus;
  askStatus?: AskServiceStatus;
  readonly formToken?: string;
}

export interface PortalCadenceLoaderData {
  content: PortalCadenceContent;
  presets: readonly CadencePreset[];
  quota?: QuotaStatus;
  recentRuns?: readonly CadenceRunResult[];
  goldenRuns?: readonly CadenceRunResult[];
}

export interface PortalContactLoaderData {
  content: PortalContactContent;
  formToken?: string;
}

export interface AdminRootLoaderData {
  chrome: AdminChromeContent;
  terminal?: TerminalProfileData;
  session?: AuthSession | null;
  authMeta?: {
    totpEnabled: boolean;
    passkeyCount: number;
  };
  runtimeSeo?: DocumentSeoRuntimeConfig;
}

export interface AdminHomeLoaderData {
  content: AdminHomeContent;
  menuItems: readonly MenuItem[];
}

export interface AdminAnalyticsSummary {
  totalSessions: number;
  totalEvents: number;
}
