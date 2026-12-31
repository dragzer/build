// Vite dev plugin for dev-gui's zero-copy dev mode.
//
// dev-gui starts Vite from system/admin with
//   DEV_GUI_VITE_PLUGIN=<this file>
//   DEV_GUI_VITE_CONFIG=<gen>/vite.json
// and system/admin/vite.config.ts appends the plugin returned by default().
//
// The plugin lets the Vite dev server read plugin sources and generated host
// files in place (no staging copy):
//   - @/router/page-map, @/plugins/registry and @/locales/*.json resolve to the
//     generated copies in the gen dir (host files patched with the selected
//     plugins, locales merged with plugin fragments);
//   - @/pages/** not present in the host checkout falls back to the plugin
//     repository's admin/pages directory;
//   - @/plugins/<id>/shared/** resolves to the plugin repository's admin/shared.

import fs from 'node:fs';
import path from 'node:path';

function readConfig() {
  const file = process.env.DEV_GUI_VITE_CONFIG;
  if (!file) throw new Error('DEV_GUI_VITE_CONFIG is not set');
  return JSON.parse(fs.readFileSync(file, 'utf8'));
}

const MODULE_EXTS = [
  '',
  '.tsx',
  '.ts',
  '.jsx',
  '.js',
  '.mjs',
  '.json',
  '/index.tsx',
  '/index.ts',
  '/index.jsx',
  '/index.js',
];

function stripQuery(spec) {
  const at = spec.search(/[?#]/);
  return at < 0 ? spec : spec.slice(0, at);
}

function tryFile(base, exts = MODULE_EXTS) {
  for (const ext of exts) {
    const candidate = base + ext;
    try {
      if (fs.statSync(candidate).isFile()) return candidate;
    } catch {
      // keep probing extensions
    }
  }
  return null;
}

export default function devGuiPlugin() {
  const cfg = readConfig();
  const root = path.resolve(cfg.root);
  const srcDir = path.resolve(cfg.srcDir);
  const genAdmin = path.resolve(cfg.genAdmin);
  const plugins = (cfg.plugins || []).map((p) => ({
    id: p.id,
    adminDir: path.resolve(p.adminDir),
  }));
  const generated = {
    'router/page-map': path.join(genAdmin, 'page-map.tsx'),
    'router/page-map.tsx': path.join(genAdmin, 'page-map.tsx'),
    'plugins/registry': path.join(genAdmin, 'registry.tsx'),
    'plugins/registry.tsx': path.join(genAdmin, 'registry.tsx'),
    'locales/zh.json': path.join(genAdmin, 'locales', 'zh.json'),
    'locales/en.json': path.join(genAdmin, 'locales', 'en.json'),
  };

  function resolveRel(rel) {
    const clean = rel.replace(/\\/g, '/').replace(/^\.\//, '');
    if (generated[clean]) return generated[clean];
    if (clean.startsWith('pages/')) {
      const rest = clean.slice('pages/'.length);
      if (tryFile(path.join(srcDir, 'pages', rest))) return null;
      for (const plugin of plugins) {
        const found = tryFile(path.join(plugin.adminDir, 'pages', rest));
        if (found) return found;
      }
      return null;
    }
    const shared = /^plugins\/([^/]+)\/shared\/(.+)$/.exec(clean);
    if (shared) {
      const plugin = plugins.find((p) => p.id === shared[1]);
      if (plugin) return tryFile(path.join(plugin.adminDir, 'shared', shared[2]));
    }
    return null;
  }

  function resolveAbs(file) {
    const rel = path.relative(srcDir, file).replace(/\\/g, '/');
    if (rel.startsWith('..')) return null;
    return resolveRel(rel);
  }

  return {
    name: 'dev-gui-zero-copy',
    enforce: 'pre',
    resolveId(source, importer) {
      const spec = stripQuery(source);
      if (spec.startsWith('@/')) return resolveRel(spec.slice(2));
      if (path.isAbsolute(spec)) return resolveAbs(spec);
      if (spec.startsWith('.') && importer) {
        const abs = path.resolve(path.dirname(stripQuery(importer)), spec);
        return resolveAbs(abs);
      }
      return null;
    },
    config() {
      const allow = [root, srcDir, genAdmin, ...plugins.map((p) => p.adminDir)];
      return { server: { fs: { allow } } };
    },
    configureServer(server) {
      for (const dir of [genAdmin, ...plugins.map((p) => p.adminDir)]) {
        server.watcher.add(dir);
      }
    },
  };
}
