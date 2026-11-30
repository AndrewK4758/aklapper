import {
  buildPricingGuideResponse,
  methodNotAllowedResponse,
  pricingGuideNotFoundResponse,
  readPricingGuideAsset,
} from '../lib/pricing-guide-asset.server';

export async function loader({ request }: { request: Request }): Promise<Response> {
  if (request.method !== 'GET' && request.method !== 'HEAD') {
    return methodNotAllowedResponse();
  }
  const html = await readPricingGuideAsset('andrew-klapper-pricing-guide.html');
  if (!html) {
    return pricingGuideNotFoundResponse();
  }
  return buildPricingGuideResponse(html, 'text/html; charset=utf-8');
}

export function action(): Response {
  return methodNotAllowedResponse();
}
