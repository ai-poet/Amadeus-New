// 当前版本的包入口没有导出类型，显式引用随包发布的声明以保留类型检查。
// highlight.js 11.7 的 exports 没有把类型映射出来，moduleResolution=bundler 下
// 只能显式引用随包发布的声明，否则 TS7016。
/// <reference types="highlight.js/types/index.d.ts" />
import hljs from 'highlight.js';
import MarkdownIt from 'markdown-it';
import mdKatex from 'markdown-it-katex-gpt';

export function isImageUrl(url: string): boolean {
  return /^https?:\/\/[^\s/?#]+\/[^\s?#<>]*\.(?:png|jpe?g|gif|webp)(?:\?[^\s<>]*)?$/i.test(url);
}

export function normalizeImageUrls(text: string): string {
  // 示例代码里的地址必须能原样复制，流式回复中还没闭合的围栏也要保留。
  let fence = '';
  return text.replace(/[^\r\n]+/g, (line) => {
    const marker = /^ {0,3}(`{3,}|~{3,})/.exec(line)?.[1];
    if (fence) {
      if (marker && marker.startsWith(fence) && line.trim() === marker) fence = '';
      return line;
    }
    if (marker) fence = marker;
    if (/^(?: {4}|\t)/.test(line)) return line;
    const url = line.trim();
    return isImageUrl(url) ? `![图片](${url})` : line;
  });
}

let renderer: MarkdownIt | undefined;

function createRenderer(): MarkdownIt {
  const md: MarkdownIt = new MarkdownIt({
    html: false,
    linkify: true,
    breaks: true,
    highlight(code, lang) {
      const highlighted = lang && hljs.getLanguage(lang)
        ? hljs.highlight(code, { language: lang }).value
        : hljs.highlightAuto(code).value;
      // 围栏语言来自消息正文，和代码一样不能直接插入 HTML。
      const name = md.utils.escapeHtml(lang || 'text');
      return `<pre class="md-code" data-lang="${name}"><code class="hljs language-${name}">${highlighted}</code></pre>`;
    },
  });
  md.use(mdKatex, {
    delimiters: [
      { left: '\\[', right: '\\]', display: true },
      { left: '\\(', right: '\\)', display: false },
      // 与老 Web 一致：不认单 $ —— 中文对话里「$5 到 $10」这种价格会被误当公式
      { left: '$$', right: '$$', display: false },
    ],
  });

  // 默认校验拒绝危险地址后会把整段语法当正文显示。先清空目标，保留链接文字。
  const normalize = md.normalizeLink;
  md.normalizeLink = (url) => {
    const href = normalize(url);
    return md.validateLink(href) ? href : '';
  };
  md.renderer.rules.link_open = (tokens, i, options, _env, self) => {
    const token = tokens[i];
    token.attrSet('target', '_blank');
    token.attrSet('rel', 'noopener noreferrer');
    return self.renderToken(tokens, i, options);
  };
  md.renderer.rules.image = (tokens, i, options, env, self) => {
    const token = tokens[i];
    const src = token.attrGet('src') ?? '';
    // data:image 只放行位图；SVG 可以内嵌脚本，不能让它进 img 的 src
    if (!/^(?:https?:\/\/|data:image\/(?:png|jpe?g|gif|webp);base64,)/i.test(src)) return '';
    const alt = self.renderInlineAsText(token.children ?? [], options, env);
    const escape = md.utils.escapeHtml;
    return `<img class="md-img" src="${escape(src)}" alt="${escape(alt)}" loading="lazy" referrerpolicy="no-referrer">`;
  };
  return md;
}

export function renderMarkdown(text: string): string {
  renderer ??= createRenderer();
  return renderer.render(normalizeImageUrls(text));
}
