import type { VercelConfig } from '@vercel/config/v1';

// Public Railway service URL, for example https://h6n-production.up.railway.app.
// Vercel proxies /api and /ack to Railway so the browser stays same-origin:
// session cookies and the CSRF Origin check keep working without CORS.
function parseRailwayBackend(raw: string | undefined): string | undefined {
  const value = raw?.trim().replace(/\/+$/, '');
  if (!value) {
    return undefined;
  }
  let url: URL;
  try {
    url = new URL(value);
  } catch {
    throw new Error('RAILWAY_BACKEND_URL must be a URL such as https://h6n-production.up.railway.app');
  }
  if (
    (url.protocol !== 'https:' && url.protocol !== 'http:') ||
    url.username !== '' ||
    url.password !== '' ||
    url.pathname !== '/' ||
    url.search !== '' ||
    url.hash !== ''
  ) {
    throw new Error('RAILWAY_BACKEND_URL must be an origin without path, query, or credentials');
  }
  return url.origin;
}

const railwayBackend = parseRailwayBackend(process.env.RAILWAY_BACKEND_URL);

if (process.env.VERCEL && !railwayBackend) {
  throw new Error('RAILWAY_BACKEND_URL is required in Vercel project environment variables');
}

export const config: VercelConfig = {
  rewrites: railwayBackend
    ? [
        {
          source: '/api/:path*',
          destination: `${railwayBackend}/api/:path*`,
          respectOriginCacheControl: false,
        },
        {
          source: '/ack/:path*',
          destination: `${railwayBackend}/ack/:path*`,
          respectOriginCacheControl: false,
        },
      ]
    : [],
};
