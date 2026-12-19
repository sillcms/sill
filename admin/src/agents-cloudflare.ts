export type CloudflareSource = { label: string; url: string };

export type CloudflareCard = {
  id: string;
  title: string;
  does: string;
  cost: string;
  risk: string;
  ours: string;
  sources: CloudflareSource[];
};

// The day the figures below were read from Cloudflare's pages. Update it with the text.
export const cloudflareChecked = '2026-12-19';

export const cloudflareCards: CloudflareCard[] = [
  {
    id: 'search-for-agents',
    title: 'Search for Agents',
    does:
      'In beta since 2026-11-25. Cloudflare indexes your site and answers agent searches at /.well-known/search on your domain, with matching content in Markdown. It crawls every 24 hours; a publish webhook can ask for a re-crawl at most every 30 seconds.',
    cost:
      '1,000 semantic and 1,000 full-text queries a month are included, then $0.75 per 1,000 semantic queries and $0.10 per 1,000 full-text queries, billed to your Cloudflare account.',
    risk:
      'Anyone can call it. Cloudflare documents no limit on the endpoint and no spending cap, so a busy or abusive caller raises your bill.',
    ours:
      'Sill answers /.well-known/search itself when "Answer searches from agents" is on. Turn on one of the two, not both: Cloudflare serves the address before the request reaches Sill.',
    sources: [
      { label: 'Announcement', url: 'https://blog.cloudflare.com/search-for-agents/' },
      { label: 'How to set it up', url: 'https://developers.cloudflare.com/ai-search/how-to/search-for-agents/' },
      { label: 'Limits and pricing', url: 'https://developers.cloudflare.com/ai-search/platform/limits-pricing/' },
    ],
  },
  {
    id: 'markdown-for-agents',
    title: 'Markdown for Agents',
    does:
      'Converts a page to Markdown at the edge when an agent asks for it with Accept: text/markdown. Pages over 6 MiB of HTML are cut short.',
    cost: 'No charge on the Pro, Business and Enterprise plans. Not available on the Free plan.',
    risk:
      'When the page sends no Content-Signal header, Cloudflare adds one that allows AI training, search and AI input, which may be wider than your AI usage policy.',
    ours:
      'Sill already serves a Markdown copy of each page with your Content-Signal, which Cloudflare keeps. Turning both on is safe; ours is enough on its own.',
    sources: [
      { label: 'Documentation', url: 'https://developers.cloudflare.com/fundamentals/reference/markdown-for-agents/' },
      { label: 'Announcement', url: 'https://blog.cloudflare.com/markdown-for-agents/' },
    ],
  },
  {
    id: 'ai-crawl-control',
    title: 'AI Crawl Control',
    does:
      'Shows which AI crawlers visit your site and lets you allow or block each one at Cloudflare, and tracks which crawlers ignore robots.txt.',
    cost: 'Included on all Cloudflare plans.',
    risk:
      'A block set at Cloudflare wins over the crawler rules here, and this screen cannot see it. A crawler allowed here can still be refused there.',
    ours:
      'Sill’s crawler rules go into robots.txt, which polite crawlers follow. Cloudflare enforces its rules on every request, polite or not.',
    sources: [{ label: 'Documentation', url: 'https://developers.cloudflare.com/ai-crawl-control/' }],
  },
  {
    id: 'pay-per-crawl',
    title: 'Pay per crawl',
    does:
      'Charges AI crawlers a price you set for each page they fetch. A crawler that does not pay gets 402 Payment Required; Cloudflare collects the money as merchant of record.',
    cost: 'In closed beta: you apply to join. Cloudflare does not publish its fees.',
    risk:
      'A crawler that will not pay stops reading your pages, which can take you out of that AI’s answers. A block in Cloudflare’s WAF or Bot Management overrides the charge.',
    ours:
      'Sill has no paid access of its own. Your AI usage policy and crawler rules still apply to crawlers that pay.',
    sources: [
      { label: 'Documentation', url: 'https://developers.cloudflare.com/ai-crawl-control/features/pay-per-crawl/what-is-pay-per-crawl/' },
      { label: 'Announcement', url: 'https://blog.cloudflare.com/introducing-pay-per-crawl/' },
    ],
  },
];
