// Tests for the zero-copy Vite dev plugin (dev-plugin.mjs).
// Run with: node --test deploy/dev-gui/vite/dev-plugin.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const pluginUrl = pathToFileURL(path.join(here, 'dev-plugin.mjs')).href;

function write(file, content = '') {
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, content);
}

function makeFixture() {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'dev-gui-vite-plugin-'));
  const srcDir = path.join(root, 'system', 'admin', 'src');
  const genAdmin = path.join(root, 'build', 'bin', 'dev-gui', 'state', '.gen', '0123456789abcdef', 'admin');
  const memberAdmin = path.join(root, 'member', 'admin');
  const noticeAdmin = path.join(root, 'notice', 'admin');

  // Host checkout files.
  write(path.join(srcDir, 'pages', 'home.tsx'), 'export default function Home() {}\n');
  write(path.join(srcDir, 'router', 'page-map.tsx'), 'export const pageMap = {};\n');

  // Generated files.
  write(path.join(genAdmin, 'page-map.tsx'), '// generated\n');
  write(path.join(genAdmin, 'registry.tsx'), '// generated\n');
  write(path.join(genAdmin, 'locales', 'zh.json'), '{}\n');
  write(path.join(genAdmin, 'locales', 'en.json'), '{}\n');

  // External plugin admin trees.
  write(path.join(memberAdmin, 'pages', 'member', 'list.tsx'), '// member list\n');
  write(path.join(memberAdmin, 'pages', 'member', 'plugin-ui.tsx'), '// member ui\n');
  write(path.join(memberAdmin, 'shared', 'api.ts'), '// member api\n');
  write(path.join(noticeAdmin, 'pages', 'notice', 'list.tsx'), '// notice list\n');

  const cfg = {
    root,
    srcDir,
    genAdmin,
    plugins: [
      { id: 'member', adminDir: memberAdmin },
      { id: 'notice', adminDir: noticeAdmin },
    ],
  };
  return { root, srcDir, genAdmin, memberAdmin, noticeAdmin, cfg };
}

function loadPlugin(cfg) {
  const cfgFile = path.join(cfg.root, 'vite.json');
  fs.writeFileSync(cfgFile, JSON.stringify(cfg));
  process.env.DEV_GUI_VITE_CONFIG = cfgFile;
  delete process.env.DEV_GUI_VITE_PLUGIN;
  return import(pluginUrl).then((mod) => mod.default());
}

test('resolves generated host modules to the gen directory', async () => {
  const fx = makeFixture();
  const prev = process.env.DEV_GUI_VITE_CONFIG;
  try {
    const plugin = await loadPlugin(fx.cfg);
    const expectGen = (spec, file) =>
      assert.equal(plugin.resolveId(spec, path.join(fx.srcDir, 'main.tsx')), path.join(fx.genAdmin, file), spec);

    expectGen('@/router/page-map', 'page-map.tsx');
    expectGen('@/router/page-map.tsx', 'page-map.tsx');
    expectGen('@/plugins/registry', 'registry.tsx');
    expectGen('@/plugins/registry.tsx', 'registry.tsx');
    expectGen('@/locales/zh.json', path.join('locales', 'zh.json'));
    expectGen('@/locales/en.json', path.join('locales', 'en.json'));

    // Query strings must not defeat resolution (Vite adds ?import / ?t=...).
    expectGen('@/router/page-map?import', 'page-map.tsx');
    expectGen('@/locales/zh.json?raw', path.join('locales', 'zh.json'));

    // Absolute and relative imports of a generated host file resolve too.
    assert.equal(
      plugin.resolveId(path.join(fx.srcDir, 'router', 'page-map.tsx'), undefined),
      path.join(fx.genAdmin, 'page-map.tsx'),
    );
    assert.equal(
      plugin.resolveId('./page-map', path.join(fx.srcDir, 'router', 'page-map.tsx')),
      path.join(fx.genAdmin, 'page-map.tsx'),
    );
  } finally {
    if (prev === undefined) delete process.env.DEV_GUI_VITE_CONFIG;
    else process.env.DEV_GUI_VITE_CONFIG = prev;
    fs.rmSync(fx.root, { recursive: true, force: true });
  }
});

test('falls back to plugin pages and shared modules', async () => {
  const fx = makeFixture();
  const prev = process.env.DEV_GUI_VITE_CONFIG;
  try {
    const plugin = await loadPlugin(fx.cfg);
    // Host page exists -> plugin must not hijack it.
    assert.equal(plugin.resolveId('@/pages/home', undefined), null);
    // Missing host page -> plugin checkout.
    assert.equal(
      plugin.resolveId('@/pages/member/list', undefined),
      path.join(fx.memberAdmin, 'pages', 'member', 'list.tsx'),
    );
    assert.equal(
      plugin.resolveId('@/pages/member/plugin-ui', undefined),
      path.join(fx.memberAdmin, 'pages', 'member', 'plugin-ui.tsx'),
    );
    assert.equal(
      plugin.resolveId('@/pages/notice/list', undefined),
      path.join(fx.noticeAdmin, 'pages', 'notice', 'list.tsx'),
    );
    assert.equal(plugin.resolveId('@/pages/member/missing', undefined), null);
    assert.equal(plugin.resolveId('@/pages/unknown/list', undefined), null);

    // Plugin shared modules resolve by plugin id; missing or unknown ones stay null.
    assert.equal(
      plugin.resolveId('@/plugins/member/shared/api', undefined),
      path.join(fx.memberAdmin, 'shared', 'api.ts'),
    );
    assert.equal(plugin.resolveId('@/plugins/member/shared/missing', undefined), null);
    assert.equal(plugin.resolveId('@/plugins/unknown/shared/api', undefined), null);

    // Relative imports from host or plugin files that stay inside srcDir use the
    // generated mapping; paths outside srcDir are left to Vite.
    assert.equal(plugin.resolveId('./locals', path.join(fx.memberAdmin, 'pages', 'member', 'list.tsx')), null);
    assert.equal(plugin.resolveId('react', undefined), null);
    assert.equal(plugin.resolveId('@/pages/home', undefined), null);
    assert.equal(plugin.resolveId(path.join(fx.root, 'elsewhere.ts'), undefined), null);
  } finally {
    if (prev === undefined) delete process.env.DEV_GUI_VITE_CONFIG;
    else process.env.DEV_GUI_VITE_CONFIG = prev;
    fs.rmSync(fx.root, { recursive: true, force: true });
  }
});

test('allows and watches the gen dir plus every plugin admin dir', async () => {
  const fx = makeFixture();
  const prev = process.env.DEV_GUI_VITE_CONFIG;
  try {
    const plugin = await loadPlugin(fx.cfg);
    const cfg = plugin.config();
    const allow = cfg.server.fs.allow;
    for (const dir of [fx.root, fx.srcDir, fx.genAdmin, fx.memberAdmin, fx.noticeAdmin]) {
      assert.ok(allow.includes(dir), `fs.allow missing ${dir}: ${JSON.stringify(allow)}`);
    }

    const added = [];
    plugin.configureServer({ watcher: { add: (dir) => added.push(dir) } });
    assert.deepEqual(added, [fx.genAdmin, fx.memberAdmin, fx.noticeAdmin]);
  } finally {
    if (prev === undefined) delete process.env.DEV_GUI_VITE_CONFIG;
    else process.env.DEV_GUI_VITE_CONFIG = prev;
    fs.rmSync(fx.root, { recursive: true, force: true });
  }
});

test('fails fast when the generated Vite config env var is missing', async () => {
  const prev = process.env.DEV_GUI_VITE_CONFIG;
  delete process.env.DEV_GUI_VITE_CONFIG;
  try {
    const mod = await import(pluginUrl);
    assert.throws(() => mod.default(), /DEV_GUI_VITE_CONFIG/);
  } finally {
    if (prev !== undefined) process.env.DEV_GUI_VITE_CONFIG = prev;
  }
});
