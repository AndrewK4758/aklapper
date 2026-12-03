import { describe, expect, it } from 'vitest';

import {
  createDynamicIpBlocklist,
  createIpBlockMatcher,
  parseStaticBlockedCidrs,
} from './ip-blocklist.ts';

describe('ip-blocklist', () => {
  it('matches single IPs, IPv4 CIDRs, IPv4-mapped IPv6, and IPv6 CIDRs', () => {
    const matcher = createIpBlockMatcher([
      '80.94.95.0/24',
      '167.99.108.91',
      '2a02:c207:2325:5043::/64',
    ]);

    expect(matcher.match('80.94.95.173')).toBe('80.94.95.0/24');
    expect(matcher.match('::ffff:80.94.95.173')).toBe('80.94.95.0/24');
    expect(matcher.match('167.99.108.91')).toBe('167.99.108.91/32');
    expect(matcher.match('2a02:c207:2325:5043::1')).toBe('2a02:c207:2325:5043::/64');
    expect(matcher.match('8.8.8.8')).toBeNull();
    expect(matcher.match('not-an-ip')).toBeNull();
  });

  it('merges static and dynamic CIDRs and preserves last known rules on refresh error', async () => {
    let failNext = false;
    const blocklist = createDynamicIpBlocklist({
      staticCidrs: parseStaticBlockedCidrs('198.51.100.10/32'),
      ttlMs: 1,
      fetchDynamicCidrs: async () => {
        if (failNext) {
          throw new Error('transient grpc outage');
        }
        return ['80.94.95.0/24'];
      },
    });

    expect(await blocklist.match('80.94.95.173')).toBe('80.94.95.0/24');
    expect(await blocklist.match('198.51.100.10')).toBe('198.51.100.10/32');

    failNext = true;
    blocklist.invalidate();
    expect(await blocklist.match('80.94.95.173')).toBe('80.94.95.0/24');
  });
});
