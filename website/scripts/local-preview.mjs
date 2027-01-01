import {spawnSync} from 'node:child_process';

// Cross-platform local preview at http://127.0.0.1:5270/ (no /build/ prefix),
// while the GitHub Pages project site keeps baseUrl `/build/`.
const mode = process.argv[2] === 'build' ? 'build' : 'serve';
const outDir = 'build-local-site';
const args = mode === 'build'
  ? ['docusaurus', 'build', '--out-dir', outDir]
  : ['docusaurus', 'serve', '--dir', outDir, '--port', '5270', '--host', '127.0.0.1'];

const result = spawnSync('npx', args, {
  stdio: 'inherit',
  shell: process.platform === 'win32',
  env: {...process.env, DZ_DOCS_BASE_URL: '/'},
});

process.exit(result.status ?? 1);
