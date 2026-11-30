import {
  buildPricingGuideResponse,
  methodNotAllowedResponse,
  pricingGuideNotFoundResponse,
  readPricingGuideAsset,
} from '../lib/pricing-guide-asset.server';

const PDF_DISPOSITION = 'inline; filename="andrew-klapper-pricing-guide.pdf"';

export async function loader({ request }: { request: Request }): Promise<Response> {
  if (request.method !== 'GET' && request.method !== 'HEAD') {
    return methodNotAllowedResponse();
  }
  const pdf = await readPricingGuideAsset('andrew-klapper-pricing-guide.pdf');
  if (!pdf) {
    return pricingGuideNotFoundResponse();
  }
  return buildPricingGuideResponse(pdf, 'application/pdf', PDF_DISPOSITION);
}

export function action(): Response {
  return methodNotAllowedResponse();
}
