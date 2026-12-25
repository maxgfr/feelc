// Build-time assembler for the GitHub Pages site (run by .github/workflows/pages.yml):
//   1. renders the repo's reference docs (docs/*.md) into themed HTML pages with a sidebar — single
//      source = the markdown in docs/, so the site never drifts from the repo;
//   2. generates site/examples.json from examples/*/ (title from spec.md + the .rules text) which
//      the playground loads into its example picker;
//   3. writes site/sitemap.xml from the same list of pages;
//   4. checks that every relative link in the generated docs resolves (fails the build otherwise).
// The raw ADRs in docs/adr/*.md are NOT rendered as site pages — docs/decisions.md is the one-page
// summary; ADR links resolve to the repo on GitHub. The .wasm module is built separately by the workflow.
//
// Dependency: `marked` (installed at build time via `npm i --no-save marked`, not committed).

import { marked } from "marked";
import { readFileSync, writeFileSync, readdirSync, mkdirSync, existsSync, statSync, rmSync } from "fs";
import { fileURLToPath } from "url";
import { dirname, join, basename, resolve } from "path";

const siteDir = dirname(fileURLToPath(import.meta.url));
const root = dirname(siteDir);
const docsSrc = join(root, "docs");
const examplesSrc = join(root, "examples");
const docsOut = join(siteDir, "docs");
const GH = "https://github.com/maxgfr/feelc";
const SITE = "https://feelc.maxgfr.fr/";

// Shared chrome injected into every generated page (and mirrored verbatim in the static
// site/index.html + site/playground/index.html so all surfaces share one identity + theme).
const WORDMARK =
  '<svg class="wordmark" viewBox="0 0 24 24" width="20" height="20" role="img" aria-label="feelc logo">' +
  '<rect class="mk-bg" x="2" y="2" width="20" height="20" rx="5"/>' +
  '<path class="mk-ck" d="M7 12.4l3.2 3.2L17 8.8" fill="none" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"/></svg>';
const THEME_INIT =
  `<script>(function(){var t;try{var q=new URLSearchParams(location.search).get('theme');` +
  `t=(q==='light'||q==='dark')?q:localStorage.getItem('feelc.theme');}catch(e){}` +
  `if(t!=='light'&&t!=='dark')t=matchMedia('(prefers-color-scheme: light)').matches?'light':'dark';` +
  `document.documentElement.dataset.theme=t;})();</script>`;
const THEME_TOGGLE =
  `<button id="theme-toggle" class="theme-toggle" type="button" aria-label="Toggle light or dark theme" title="Toggle theme">` +
  `<span class="icon-moon" aria-hidden="true">☾</span><span class="icon-sun" aria-hidden="true">☀</span></button>`;
const THEME_SCRIPT =
  `<script>(function(){var t=document.getElementById('theme-toggle');if(t)t.addEventListener('click',function(){` +
  `var d=document.documentElement,n=d.dataset.theme==='light'?'dark':'light';d.dataset.theme=n;` +
  `try{localStorage.setItem('feelc.theme',n);}catch(e){}});` +
  `var m=document.getElementById('docs-nav-toggle');if(m)m.addEventListener('click',function(){` +
  `var x=document.body.classList.toggle('nav-open');m.setAttribute('aria-expanded',String(x));});})();</script>`;

marked.setOptions({ gfm: true, breaks: false });

// Ordered reference docs. The first (`index.html`, from docs/README.md) is the docs landing map. `href`
// is the output filename under site/docs/; `file` is the source path relative to docs/; `description` is
// what a search engine shows under the title.
const DOCS = [
  {
    href: "index.html",
    file: "README.md",
    title: "Overview",
    description: "Documentation map of feelc, a DMN/FEEL business rules engine: the language, the command line, the HTTP API, the npm package and the design decisions.",
  },
  {
    href: "dsl-grammar.html",
    file: "dsl-grammar.md",
    title: "DSL grammar",
    description: "Grammar of the .rules language of feelc: models, inputs with their domains, decision tables, hit policies and expressions, with what the parser refuses.",
  },
  {
    href: "feel-subset.html",
    file: "feel-subset.md",
    title: "FEEL subset",
    description: "Which FEEL expressions, operators and built-in functions feelc supports, and which ones its compiler refuses because they are out of its scope.",
  },
  {
    href: "cli.html",
    file: "cli.md",
    title: "CLI reference",
    description: "Every command of the feelc binary, from verify and run to the DMN import and the HTTP server, with their flags, inputs and exit codes.",
  },
  {
    href: "http-api.html",
    file: "http-api.md",
    title: "HTTP API",
    description: "Every route of feelc serve: evaluate decisions, verify and explain a model over HTTP, with body limits, authentication, cross-origin rules and status codes.",
  },
  {
    href: "embedding.html",
    file: "embedding.md",
    title: "Embed in your app",
    description: "Run the feelc rules engine inside a TypeScript app as WebAssembly, in the browser, Node, bundlers and edge runtimes, with the npm package feelc.",
  },
  {
    href: "project-mode.html",
    file: "project-mode.md",
    title: "Project mode",
    description: "Split a large set of business rules into modules linked into one model, with references between modules and one verification for the whole project.",
  },
  {
    href: "ai-authoring.html",
    file: "ai-authoring.md",
    title: "AI authoring",
    description: "How a language model of your choice drafts business rules that the feelc engine then compiles, verifies and runs, with no model at execution time.",
  },
  {
    href: "mcp.html",
    file: "mcp.md",
    title: "MCP server",
    description: "Give a coding agent the feelc engine as a Model Context Protocol server, so it can write rules, verify them, run them and explain their decisions.",
  },
  {
    href: "ir-format.html",
    file: "ir-format.md",
    title: "IR format",
    description: "The compiled form of a feelc model and its binary file: decision graph, normalized tables, bytecode, canonical serialization and the hash of a model.",
  },
  {
    href: "error-schema.html",
    file: "error-schema.md",
    title: "Error schema",
    description: "The errors feelc reports when a rules file does not compile: codes, positions, suggestions and the JSON form that scripts and agents can read.",
  },
  {
    href: "architecture.html",
    file: "architecture.md",
    title: "Architecture",
    description: "A one-page map of the feelc code for contributors: from the parser to the compiler, the verification and the virtual machine that runs decisions.",
  },
  {
    href: "comparison.html",
    file: "comparison.md",
    title: "Comparison & gaps",
    description: "How feelc compares with json-rules-engine, json-logic, GoRules ZEN, node-rules and DMN engines such as Drools, and what it leaves out on purpose.",
  },
  {
    href: "conformance.html",
    file: "conformance.md",
    title: "Conformance",
    description: "What feelc passes and refuses in the official DMN Technology Compatibility Kit, and how it answers the scenarios of six other rule engines.",
  },
  {
    href: "benchmarks.html",
    file: "benchmarks.md",
    title: "Benchmarks",
    description: "Speed of the feelc engine as a native Go binary and as WebAssembly in JavaScript, with the commands that reproduce each measurement.",
  },
  {
    href: "competitive-report.html",
    file: "competitive-report.md",
    title: "Competitive benchmark",
    description: "The same decision and the same 200,000 rows run through feelc and six other rule engines on Node, Go, Rust and the JVM, with the method and the results.",
  },
  {
    href: "environments.html",
    file: "environments.md",
    title: "Environment matrix",
    description: "Where the feelc engine runs, from Go, Node, Bun and Deno to browsers and edge workers, and how each environment is checked.",
  },
  {
    href: "decisions.html",
    file: "decisions.md",
    title: "Decisions",
    description: "The engineering decisions behind feelc, one line each: exact decimals, error semantics, binary format, verification and authoring with a language model.",
  },
];

const esc = (s) => String(s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");

// docUrl is the one address of a doc page: the landing page answers at docs/, without its file name.
const docUrl = (d) => `${SITE}docs/${d.href === "index.html" ? "" : d.href}`;

function sidebar(activeHref) {
  return (
    "<h4>Reference</h4>" +
    DOCS.map((d) => `<a href="${d.href}"${d.href === activeHref ? ' class="active" aria-current="page"' : ""}>${esc(d.title)}</a>`).join("\n")
  );
}

function page(doc, contentHtml) {
  const title = `${esc(doc.title)} · feelc business rules engine`;
  return `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>${title}</title>
  <meta name="description" content="${esc(doc.description)}" />
  <link rel="canonical" href="${docUrl(doc)}" />
  <meta property="og:type" content="article" />
  <meta property="og:site_name" content="feelc" />
  <meta property="og:title" content="${title}" />
  <meta property="og:description" content="${esc(doc.description)}" />
  <meta property="og:url" content="${docUrl(doc)}" />
  <meta property="og:image" content="${SITE}og.png" />
  <meta property="og:image:width" content="1200" />
  <meta property="og:image:height" content="630" />
  <meta name="twitter:card" content="summary_large_image" />
  ${THEME_INIT}
  <link rel="icon" href="../favicon.ico" sizes="48x48" />
  <link rel="icon" href="../icon.svg" type="image/svg+xml" />
  <link rel="stylesheet" href="../theme.css" />
  <link rel="stylesheet" href="../style.css" />
</head>
<body>
  <a class="skip-link" href="#content">Skip to content</a>
  <nav class="nav">
    <button id="docs-nav-toggle" class="docs-nav-toggle" type="button" aria-label="Toggle navigation" aria-expanded="false" aria-controls="docs-aside">☰</button>
    <a class="brand" href="../">${WORDMARK} feelc<span> · docs</span></a>
    <div class="links">
      <a href="../playground/">Playground</a>
      <a href="${GH}" target="_blank" rel="noopener">GitHub</a>
      ${THEME_TOGGLE}
    </div>
  </nav>
  <div class="docs">
    <aside id="docs-aside">${sidebar(doc.href)}</aside>
    <main class="content" id="content">${contentHtml}</main>
  </div>
  <footer class="site">
    feelc · MIT · <a href="${GH}" target="_blank" rel="noopener">github.com/maxgfr/feelc</a> · <a href="https://maxgfr.fr/">Maxime Golfier</a>
  </footer>
  ${THEME_SCRIPT}
</body>
</html>
`;
}

// fixLinks rewrites relative .md links so cross-references resolve on the site: ADR links and links that
// escape docs/ (root README/CONTRIBUTING/…) go to GitHub; docs/README.md → index.html; siblings → .html.
function fixLinks(html) {
  return html.replace(/href="(?!https?:\/\/|#|mailto:)([^"#]+?)\.md(#[^"]*)?"/g, (_m, path, frag) => {
    frag = frag || "";
    const segs = path.split("/");
    const base = segs[segs.length - 1];
    if (segs.includes("adr")) return `href="${GH}/blob/main/docs/adr/${base}.md${frag}"`;
    if (base === "README" && path.includes("../")) return `href="${GH}#readme"`;
    if (path.includes("../")) return `href="${GH}/blob/main/${base}.md${frag}"`;
    if (base === "README") return `href="index.html${frag}"`;
    return `href="${base}.html${frag}"`;
  });
}

function renderDocs() {
  rmSync(docsOut, { recursive: true, force: true }); // drop any stale output (e.g. old per-ADR pages)
  mkdirSync(docsOut, { recursive: true });
  for (const d of DOCS) {
    const md = readFileSync(join(docsSrc, d.file), "utf8");
    // a11y: marked emits bare <th> (column headers) — add scope="col" for cell↔header association.
    const html = fixLinks(marked.parse(md)).replace(/<th(\s|>)/g, '<th scope="col"$1');
    writeFileSync(join(docsOut, d.href), page(d, html));
    console.log("docs:", d.href);
  }
}

// checkLinks walks the generated docs and fails the build on any relative href whose target is missing.
function checkLinks() {
  const broken = [];
  const walk = (dir) => {
    for (const e of readdirSync(dir, { withFileTypes: true })) {
      const p = join(dir, e.name);
      if (e.isDirectory()) {
        walk(p);
        continue;
      }
      if (!e.name.endsWith(".html")) continue;
      const html = readFileSync(p, "utf8");
      for (const m of html.matchAll(/href="(?!https?:\/\/|#|mailto:)([^"#]+?)(#[^"]*)?"/g)) {
        let target = m[1];
        if (target.endsWith("/")) target += "index.html";
        if (!existsSync(resolve(dirname(p), target))) broken.push(`${p} → ${m[1]}`);
      }
    }
  };
  walk(docsOut);
  if (broken.length) throw new Error(`broken relative link(s) in generated docs:\n  ${broken.join("\n  ")}`);
  console.log("link check: ok");
}

// buildSitemap lists the pages of the site: the static ones and every generated doc.
function buildSitemap() {
  const urls = [SITE, `${SITE}fr/`, `${SITE}playground/`, ...DOCS.map(docUrl)];
  const body = urls.map((u) => `  <url><loc>${u}</loc></url>\n`).join("");
  writeFileSync(
    join(siteDir, "sitemap.xml"),
    `<?xml version="1.0" encoding="UTF-8"?>\n<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">\n${body}</urlset>\n`,
  );
  console.log(`sitemap: ${urls.length} pages → site/sitemap.xml`);
}

// title pulls the first markdown heading (or first non-empty line) from a markdown file.
function titleFrom(specPath, fallback) {
  if (!existsSync(specPath)) return fallback;
  for (const line of readFileSync(specPath, "utf8").split("\n")) {
    const t = line.trim();
    if (!t) continue;
    return t.replace(/^#+\s*/, "");
  }
  return fallback;
}

function buildExamples() {
  const out = [];
  for (const name of readdirSync(examplesSrc).sort()) {
    const dir = join(examplesSrc, name);
    if (!statSync(dir).isDirectory()) continue;
    const rulesFile = readdirSync(dir).find((f) => f.endsWith(".rules"));
    if (!rulesFile) continue;
    out.push({
      name,
      title: titleFrom(join(dir, "spec.md"), name),
      file: basename(rulesFile),
      rules: readFileSync(join(dir, rulesFile), "utf8"),
    });
  }
  writeFileSync(join(siteDir, "examples.json"), JSON.stringify(out, null, 2));
  console.log(`examples: ${out.length} → site/examples.json`);
}

// copyShared mirrors the single source of truth for the reactive renderers (the embedded serve --ui's
// shared.js) into the playground, so the WASM playground and `feelc serve --ui` can never drift.
function copyShared() {
  const src = join(root, "internal", "service", "web", "shared.js");
  const dst = join(siteDir, "playground", "shared.js");
  writeFileSync(dst, readFileSync(src, "utf8"));
  console.log("shared: internal/service/web/shared.js -> site/playground/shared.js");
}

// copyTheme mirrors the design-system stylesheet (tokens + base + shared components, the single source
// of truth in the embedded serve --ui) into the site, so the playground and docs share one identity and
// the light/dark palette is defined exactly once — same anti-drift contract as copyShared().
function copyTheme() {
  const src = join(root, "internal", "service", "web", "theme.css");
  const dst = join(siteDir, "theme.css");
  writeFileSync(dst, readFileSync(src, "utf8"));
  console.log("theme: internal/service/web/theme.css -> site/theme.css");
}

renderDocs();
copyShared();
copyTheme();
buildExamples();
buildSitemap();
checkLinks();
