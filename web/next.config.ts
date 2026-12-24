import type { NextConfig } from 'next';

const nextConfig: NextConfig = {
  output: 'export',
  trailingSlash: true,
  images: { unoptimized: true },
  reactStrictMode: true,
  // Keep `next dev` from generating an AGENTS.md inside web/.
  agentRules: false,
};

export default nextConfig;
