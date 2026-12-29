import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';

const site = process.env.SITE_URL?.trim() || undefined;
if (site) {
  const url = new URL(site);
  if (url.protocol !== 'https:' || url.pathname !== '/' || url.search || url.hash || url.username || url.password) {
    throw new Error('SITE_URL must be an HTTPS origin without a path, query, fragment, or credentials.');
  }
}
const page = (label, zh, slug) => ({ label, translations: { 'zh-CN': zh }, slug: `docs/${slug}` });
const group = (label, zh, items) => ({ label, translations: { 'zh-CN': zh }, items });

export default defineConfig({
  ...(site ? { site } : {}),
  trailingSlash: 'always',
  redirects: {
    '/docs/': '/docs/start/introduction/',
    '/zh-cn/docs/': '/zh-cn/docs/start/introduction/',
    ...Object.fromEntries(['', '/zh-cn'].flatMap(prefix => [
      [`${prefix}/docs/developers/architecture/`, `${prefix}/docs/start/introduction/`],
      [`${prefix}/docs/developers/api/`, `${prefix}/docs/hosting/bot-api/`],
      [`${prefix}/docs/developers/contributing/`, `${prefix}/docs/usage/skills/`],
      [`${prefix}/docs/chat/groups/`, `${prefix}/docs/chat/overview/`],
      [`${prefix}/docs/chat/napcat-network/`, `${prefix}/docs/chat/qq/`],
      [`${prefix}/docs/chat/platform-api/`, `${prefix}/docs/chat/overview/`],
      [`${prefix}/docs/computers/across-computers/`, `${prefix}/docs/usage/files/`],
      [`${prefix}/docs/hosting/architecture/`, `${prefix}/docs/start/introduction/`],
      [`${prefix}/docs/hosting/server-options/`, `${prefix}/docs/hosting/server/`],
      [`${prefix}/docs/hosting/command-line/`, `${prefix}/docs/hosting/security/`],
      [`${prefix}/docs/hosting/build-from-source/`, `${prefix}/docs/start/get-astral/`],
    ])),
  },
  integrations: [
    starlight({
      title: 'Astral',
      description: 'One agent. All your computers. Documentation for the open-source personal agent.',
      favicon: '/brand/astral-mark.svg',
      head: [
        {
          tag: 'meta',
          attrs: {
            property: 'og:image',
            content: site ? new URL('/brand/og-en.png', site).href : '/brand/og-en.png',
          },
        },
        {
          tag: 'meta',
          attrs: { name: 'twitter:card', content: 'summary_large_image' },
        },
      ],
      locales: {
        root: { label: 'English', lang: 'en' },
        'zh-cn': { label: '简体中文', lang: 'zh-CN' },
      },
      social: [{ icon: 'github', label: 'GitHub', href: 'https://github.com/oines/astral' }],
      customCss: ['./src/styles/docs.css'],
      components: {
        Header: './src/components/DocsHeader.astro',
        MobileMenuFooter: './src/components/DocsMobileMenuFooter.astro',
      },
      pagination: true,
      sidebar: [
        group('Getting started', '开始使用', [
          page('About Astral', '认识 Astral', 'start/introduction'),
          page('Download and install', '下载与安装', 'start/get-astral'),
          page('First-time setup', '首次配置', 'start/first-steps'),
        ]),
        group('Using Astral', '日常使用', [
          page('Sessions and subagents', '会话与子代理', 'usage/conversations'),
          page('Work graph', '工作图谱', 'usage/work-graph'),
          page('Files and multiple computers', '文件与跨电脑', 'usage/files'),
          page('Configure Bots', '配置 Bot', 'usage/bots'),
          page('Models and web search', '模型与网页搜索', 'usage/models'),
          page('Schedules and events', '计划任务与事件唤醒', 'usage/schedules'),
          page('Skills and AGENTS.md', '技能与项目说明', 'usage/skills'),
          page('Permissions and privacy', '权限与隐私', 'start/safe-use'),
        ]),
        group('Computers', '连接电脑', [
          page('Connect computers', '连接电脑', 'computers/connect'),
          page('Containers', '容器电脑', 'computers/containers'),
        ]),
        group('Chat platforms', '接入聊天', [
          page('Connect chats and groups', '接入与群聊', 'chat/overview'),
          page('Telegram', 'Telegram', 'chat/telegram'),
          page('QQ', 'QQ', 'chat/qq'),
          page('WeChat', '微信', 'chat/weixin'),
          page('Feishu', '飞书', 'chat/feishu'),
        ]),
        group('Self-hosting', '自托管与运维', [
          page('Run a Server', '部署与运行 Server', 'hosting/server'),
          page('Sign-in and security', '登录与访问安全', 'hosting/security'),
          page('Updates, backups, and storage', '升级、备份与存储', 'hosting/maintenance'),
          page('Troubleshooting', '常见问题排查', 'hosting/troubleshooting'),
          page('External apps (Bot API)', '连接外部应用（Bot API）', 'hosting/bot-api'),
          page('Compatible clients (ACP)', '连接兼容客户端（ACP）', 'hosting/acp'),
        ]),
      ],
    }),
  ],
});
