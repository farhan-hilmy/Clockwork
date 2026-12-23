import { defineConfig } from 'vitepress'

const repo = 'https://github.com/farhan-hilmy/Clockwork'

export default defineConfig({
  title: 'Clockwork',
  description: 'Self-hosted automation and task scheduling for developers.',
  // Served from https://farhan-hilmy.github.io/Clockwork/ by GitHub Pages.
  base: '/Clockwork/',
  cleanUrls: true,
  lastUpdated: true,
  // A dead internal link fails the build. Links to localhost (the server you
  // run yourself) are expected to be unreachable at build time.
  ignoreDeadLinks: 'localhostLinks',
  head: [
    // The same icon as the web UI. Head links are not rewritten for `base`.
    ['link', { rel: 'icon', type: 'image/svg+xml', href: '/Clockwork/favicon.svg' }],
    ['meta', { name: 'theme-color', content: '#E3A33B' }],
  ],
  themeConfig: {
    logo: '/favicon.svg',
    nav: [
      { text: 'Guide', link: '/guide/getting-started' },
      { text: 'API', link: '/reference/api' },
      { text: 'Architecture', link: '/reference/architecture' },
    ],
    sidebar: [
      {
        text: 'Getting started',
        items: [
          { text: 'Install and run', link: '/guide/getting-started' },
          { text: 'Configuration', link: '/guide/configuration' },
          { text: 'Upgrading', link: '/guide/upgrading' },
        ],
      },
      {
        text: 'Using Clockwork',
        items: [
          { text: 'Tasks and schedules', link: '/guide/tasks' },
          { text: 'Runs and retries', link: '/guide/runs' },
          { text: 'Applications and API keys', link: '/guide/applications' },
          { text: 'Webhooks', link: '/guide/webhooks' },
          { text: 'Check-ins (jobs elsewhere)', link: '/guide/check-ins' },
          { text: 'AI agents (MCP)', link: '/guide/mcp' },
        ],
      },
      {
        text: 'Operating',
        items: [
          { text: 'Running several instances', link: '/guide/several-instances' },
          { text: 'Monitoring', link: '/guide/monitoring' },
          { text: 'Security', link: '/guide/security' },
          { text: 'Troubleshooting', link: '/guide/troubleshooting' },
        ],
      },
      {
        text: 'Reference',
        items: [
          { text: 'API overview', link: '/reference/api' },
          { text: 'Endpoints', link: '/reference/endpoints' },
          { text: 'Architecture', link: '/reference/architecture' },
          { text: 'Design note: check-ins', link: '/reference/check-ins-design' },
        ],
      },
      {
        text: 'Contributing',
        items: [
          { text: 'Development', link: '/contributing/development' },
          { text: 'Definition of done', link: '/contributing/definition-of-done' },
          { text: 'Security review brief', link: '/contributing/security-review' },
        ],
      },
    ],
    search: { provider: 'local' },
    socialLinks: [{ icon: 'github', link: repo }],
    editLink: { pattern: `${repo}/edit/main/docs/:path`, text: 'Edit this page on GitHub' },
    outline: [2, 3],
    footer: {
      message: `Released under the <a href="${repo}/blob/main/LICENSE">Apache License 2.0</a>.`,
    },
  },
})
