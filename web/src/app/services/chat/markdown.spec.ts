import { describe, expect, it } from 'vitest';
import { isImageUrl, normalizeImageUrls, renderMarkdown } from './markdown';

describe('renderMarkdown', () => {
  it('高亮带语言的代码块', () => {
    const html = renderMarkdown('```js\nconst a = 1\n```');
    expect(html).toContain('<pre class="md-code" data-lang="js"><code class="hljs language-js">');
    expect(html).toContain('hljs-keyword');
  });

  it('未知语言及无语言自动高亮，语言与代码均转义', () => {
    expect(renderMarkdown('```\nhello\n```')).toContain('data-lang="text"');
    const html = renderMarkdown('```bad"><script>\n<script>alert(1)</script>\n```');
    expect(html).not.toContain('<script>');
    expect(html).toContain('bad&quot;&gt;&lt;script&gt;');
  });

  it('渲染表格', () => {
    expect(renderMarkdown('| a | b |\n| - | - |')).toContain('<table>');
  });

  it('渲染两项无序列表', () => {
    const html = renderMarkdown('- one\n- two');
    expect(html).toContain('<ul>');
    expect(html.match(/<li>/g)).toHaveLength(2);
  });

  it('显式和自动链接均隔离新窗口并保留换行', () => {
    const html = renderMarkdown('[x](https://e.com)\nhttps://e.com');
    expect(html.match(/target="_blank" rel="noopener noreferrer"/g)).toHaveLength(2);
    expect(html).toContain('<br>');
  });

  it('转义原始 HTML', () => {
    const html = renderMarkdown('<script>alert(1)</script>');
    expect(html).toContain('&lt;script&gt;');
    expect(html).not.toContain('<script>');
  });

  it('去掉危险链接目标', () => {
    expect(renderMarkdown('[x](javascript:alert(1))')).not.toContain('javascript:');
  });

  it('整行图片地址渲染为延迟加载的图片', () => {
    expect(renderMarkdown('https://e.com/a.png')).toContain(
      '<img class="md-img" src="https://e.com/a.png" alt="图片" loading="lazy" referrerpolicy="no-referrer">',
    );
  });

  it('带文字的行不插图', () => {
    expect(renderMarkdown('看图 https://e.com/a.png 好吗')).not.toContain('<img');
  });

  it('过滤危险、相对及非图片数据地址', () => {
    for (const src of ['javascript:alert(1)', '/x.png', 'ftp://e.com/a.jpg', 'data:text/html,abc']) {
      expect(renderMarkdown(`![x](${src})`).trim()).toBe('<p></p>');
    }
  });

  it('允许内联图片数据并转义替代文字和查询参数', () => {
    expect(renderMarkdown('![a"b](data:image/png;base64,YQ==)')).toContain('src="data:image/png;base64,YQ==" alt="a&quot;b"');
    expect(renderMarkdown('![x](https://e.com/a?x=1&y=2)')).toContain('x=1&amp;y=2');
  });

  it('只认老 Web 的三种 KaTeX 分隔符，单 $ 不当公式', () => {
    for (const formula of ['$$x^2$$', '\\(x^2\\)', '\\[x^2\\]']) {
      expect(renderMarkdown(formula)).toContain('katex');
    }
    // 价格文本不能被吞成公式
    expect(renderMarkdown('$5 到 $10')).not.toContain('katex');
  });
});

describe('isImageUrl / normalizeImageUrls', () => {
  it('只接受 HTTP(S) 图片路径及其查询参数', () => {
    for (const ext of ['png', 'JPG', 'jpeg', 'gif', 'webp']) {
      expect(isImageUrl(`http://e.com/a.${ext}?size=4`)).toBe(true);
    }
    for (const url of ['ftp://e.com/a.jpg', 'x.png', 'https://e.com/a.svg', 'https://e.com/a?q=b.jpg']) {
      expect(isImageUrl(url)).toBe(false);
    }
  });

  it('仅改写独占一行的地址，保留换行和已有语法', () => {
    const url = 'https://e.com/a.png?a=1';
    expect(normalizeImageUrls(`图\r\n${url}\r\n![x](${url})`))
      .toBe(`图\r\n![图片](${url})\r\n![x](${url})`);
  });

  it('保留围栏内及缩进代码中的地址', () => {
    const sample = '~~~text\nhttps://e.com/a.png\n~~~\n    https://e.com/b.jpg';
    expect(normalizeImageUrls(sample)).toBe(sample);
  });
});
