// Vite dev plugin for dzb's zero-copy dev mode.
//
// dzb starts Vite from system/admin with
//   DEV_VITE_PLUGIN=<this file>
//   DEV_VITE_CONFIG=<gen>/vite.json
// and system/admin/vite.config.ts appends the plugin returned by default().
//
// The plugin lets the Vite dev server read plugin sources and generated host
// files in place (no staging copy):
//   - @/router/page-map and @/plugins/registry resolve to the generated copies
//     in the gen dir (host files patched with the selected plugins);
//   - @/locales/<lang>.json resolves to a live virtual module that re-merges
//     the host locale file with every plugin fragment at request time, so
//     edits to either hot-reload immediately (devgen writes no locale copies);
//   - @/pages/** not present in the host checkout falls back to the plugin
//     repository's admin/pages directory;
//   - @/plugins/<id>/shared/** resolves to the plugin repository's admin/shared.

import fs from 'node:fs';
import path from 'node:path';

function readConfig() {
  const file = process.env.DEV_VITE_CONFIG;
  if (!file) throw new Error('DEV_VITE_CONFIG is not set');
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

export default function devVitePlugin() {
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
  };
  const LOCALE_PREFIX = '\0dzb-admin-locale:';
  // Virtual ids deliberately drop the .json suffix: a .json id would make
  // Vite's builtin json plugin parse the merged-JS module as raw JSON.
  const LOCALE_LANGS = new Set(['en', 'zh']);

  function localeFragment(lang, plugin) {
    const file = path.join(plugin.adminDir, 'locales', lang);
    return fs.existsSync(file) ? file : null;
  }

  // loadLocaleModule bakes the host locale file plus every plugin fragment
  // into one virtual module. Host and fragment files are imported as real
  // graph dependencies, so editing either invalidates this module and the
  // page hot-reloads with the fresh translations.
  function loadLocaleModule(lang) {
    const imports = [];
    const merges = [];
    const toUrl = (p) => JSON.stringify(p.replace(/\\/g, '/'));
    imports.push(`import host from ${toUrl(path.join(srcDir, 'locales', lang + '.json'))};`);
    plugins.forEach((plugin, i) => {
      const frag = localeFragment(lang + '.json', plugin);
      if (!frag) return;
      imports.push(`import frag${i} from ${toUrl(frag)};`);
      merges.push(`Object.assign(pages, owned(frag${i}, ${JSON.stringify(plugin.id)}));`);
    });
    return `${imports.join('\n')}

function owned(frag, id) {
  const out = {};
  for (const [key, value] of Object.entries(frag?.pages ?? {})) {
    if (key === id || key.startsWith(id + '_')) out[key] = value;
  }
  return out;
}

const pages = { ...(host.pages ?? {}) };
${merges.join('\n')}
export default { ...host, pages };
`;
  }

  function resolveRel(rel) {
    const clean = rel.replace(/\\/g, '/').replace(/^\.\//, '');
    if (clean.startsWith('locales/')) {
      const lang = /^(en|zh)\.json$/.exec(clean.slice('locales/'.length));
      if (lang) return LOCALE_PREFIX + lang[1];
    }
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
    name: 'dzb-zero-copy',
    enforce: 'pre',
    resolveId(source, importer) {
      // The virtual locale modules import the real host/fragment files; let
      // those absolute imports resolve on the filesystem instead of looping
      // back to the virtual ids.
      if (importer && importer.startsWith(LOCALE_PREFIX)) return null;
      const spec = stripQuery(source);
      if (spec.startsWith('@/')) return resolveRel(spec.slice(2));
      if (path.isAbsolute(spec)) return resolveAbs(spec);
      if (spec.startsWith('.') && importer) {
        const abs = path.resolve(path.dirname(stripQuery(importer)), spec);
        return resolveAbs(abs);
      }
      return null;
    },
    load(id) {
      if (id.startsWith(LOCALE_PREFIX)) {
        const lang = id.slice(LOCALE_PREFIX.length);
        if (LOCALE_LANGS.has(lang)) return loadLocaleModule(lang);
      }
      return null;
    },    config() {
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
