import { BlockList, isIP } from 'node:net';

export interface IpBlockMatcher {
  readonly cidrs: readonly string[];
  match(rawIp: string): string | null;
}

interface ParsedBlockEntry {
  readonly cidr: string;
  readonly matcher: BlockList;
}

function normalizeCandidateIp(rawIp: string): { ip: string; type: 'ipv4' | 'ipv6' } | null {
  const trimmed = rawIp.trim();
  if (!trimmed) return null;
  const unmapped = trimmed.startsWith('::ffff:') ? trimmed.slice(7) : trimmed;
  const family = isIP(unmapped);
  if (family === 4) return { ip: unmapped, type: 'ipv4' };
  if (family === 6) return { ip: unmapped, type: 'ipv6' };
  return null;
}

function parseCidrEntry(rawCidr: string): ParsedBlockEntry | null {
  const trimmed = rawCidr.trim();
  if (!trimmed) return null;
  const slashIdx = trimmed.indexOf('/');
  const blockList = new BlockList();
  try {
    if (slashIdx === -1) {
      const parsed = normalizeCandidateIp(trimmed);
      if (!parsed) return null;
      blockList.addAddress(parsed.ip, parsed.type);
      return {
        cidr: `${parsed.ip}/${parsed.type === 'ipv4' ? 32 : 128}`,
        matcher: blockList,
      };
    }
    const addrPart = trimmed.slice(0, slashIdx).trim();
    const prefix = Number.parseInt(trimmed.slice(slashIdx + 1).trim(), 10);
    const parsed = normalizeCandidateIp(addrPart);
    if (!parsed || !Number.isInteger(prefix)) return null;
    const maxBits = parsed.type === 'ipv4' ? 32 : 128;
    if (prefix < 0 || prefix > maxBits) return null;
    blockList.addSubnet(parsed.ip, prefix, parsed.type);
    return { cidr: trimmed, matcher: blockList };
  } catch {
    return null;
  }
}

export function createIpBlockMatcher(cidrs: readonly string[]): IpBlockMatcher {
  const entries: ParsedBlockEntry[] = [];
  const seen = new Set<string>();
  for (const raw of cidrs) {
    const parsed = parseCidrEntry(raw);
    if (!parsed || seen.has(parsed.cidr)) continue;
    seen.add(parsed.cidr);
    entries.push(parsed);
  }
  return {
    cidrs: entries.map(e => e.cidr),
    match(rawIp: string): string | null {
      const parsed = normalizeCandidateIp(rawIp);
      if (!parsed) return null;
      for (const entry of entries) {
        if (entry.matcher.check(parsed.ip, parsed.type)) {
          return entry.cidr;
        }
      }
      return null;
    },
  };
}

export function parseStaticBlockedCidrs(envValue: string | undefined): readonly string[] {
  if (!envValue) return [];
  return envValue
    .split(',')
    .map(part => part.trim())
    .filter(Boolean);
}

export interface DynamicIpBlocklistOptions {
  readonly staticCidrs?: readonly string[];
  readonly ttlMs?: number;
  readonly fetchDynamicCidrs: () => Promise<readonly string[]>;
}

export interface DynamicIpBlocklist {
  match(rawIp: string): Promise<string | null>;
  invalidate(): void;
}

export function createDynamicIpBlocklist(options: DynamicIpBlocklistOptions): DynamicIpBlocklist {
  const staticCidrs = options.staticCidrs ?? [];
  const ttlMs = options.ttlMs ?? 30_000;
  let currentMatcher = createIpBlockMatcher(staticCidrs);
  let expiresAt = 0;
  let inflight: Promise<void> | null = null;

  async function refreshIfNeeded(): Promise<void> {
    const now = Date.now();
    if (now < expiresAt) return;
    if (inflight) {
      await inflight;
      return;
    }
    inflight = (async () => {
      try {
        const dynamicCidrs = await options.fetchDynamicCidrs();
        currentMatcher = createIpBlockMatcher([...staticCidrs, ...dynamicCidrs]);
      } catch {
        // Fail open on transient portal-api refresh failure while preserving last known blocklist.
      } finally {
        expiresAt = Date.now() + ttlMs;
        inflight = null;
      }
    })();
    await inflight;
  }

  return {
    async match(rawIp: string): Promise<string | null> {
      await refreshIfNeeded();
      return currentMatcher.match(rawIp);
    },
    invalidate(): void {
      expiresAt = 0;
    },
  };
}
