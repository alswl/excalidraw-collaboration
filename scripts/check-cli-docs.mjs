import { readFileSync, readdirSync, statSync } from 'node:fs';
import { dirname, isAbsolute, relative, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = fileURLToPath(new URL('../', import.meta.url));
const version = 'v0.2.0';
const upstream = 'https://github.com/alswl/excalidraw-room-go';
const installer = 'https://raw.githubusercontent.com/alswl/excalidraw-room-go/master/install.sh';
const installBinary = `curl -fsSL ${installer} | EXCALIDRAW_CLI_VERSION=${version} sh`;
const installSource = `go install github.com/alswl/excalidraw-room-go/cmd/excalidraw-cli@${version}`;
const skill = 'skills/excalidraw-cli';
const guide = `${upstream}/blob/${version}/docs/agent-cli-core.md`;

// Verified against the release. Check exact URLs offline so upstream outages
// and rate limits cannot fail CI.
const upstreamLinks = new Set([
  `${upstream}/releases/tag/${version}`,
  `${upstream}/blob/${version}/Makefile`,
  guide,
  `${guide}#verify-an-initial-scene-through-a-named-local-source`,
  `${guide}#reproduce-layer-order-duplication-and-replacement-refusal`,
]);

const failures = [];
const read = (path) => readFileSync(resolve(root, path), 'utf8');
const check = (condition, message) => {
  if (!condition) failures.push(message);
};

const readme = read('README.md');
const cliSection = readme.split('\n## Collaborative drawing CLI\n')[1]?.split('\n## ')[0] ?? '';
const shellBlocks = [...cliSection.matchAll(/^```sh\n([\s\S]*?)^```$/gm)].map((block) => block[1]);
check(shellBlocks[0]?.trim() === installBinary, 'README.md: put the pinned release installer first');
check(shellBlocks[1]?.split('\n').includes(installSource), 'README.md: keep the matching Go source install');

const files = new Map([
  ['README.md', cliSection],
  ['docs/agent-cli-core.md', read('docs/agent-cli-core.md')],
  [`${skill}/SKILL.md`, read(`${skill}/SKILL.md`)],
]);
for (const name of readdirSync(resolve(root, skill, 'evals'))) {
  if (name.endsWith('.md')) {
    const path = `${skill}/evals/${name}`;
    files.set(path, read(path));
  }
}

const foundUpstream = new Set();
const headingId = (title) => title.toLowerCase().replace(/[^\p{L}\p{N}_ -]/gu, '').replaceAll(' ', '-');
function checkLink(file, link) {
  if (/^https?:\/\//.test(link)) {
    if (link.startsWith(`${upstream}/`)) {
      check(upstreamLinks.has(link), `${file}: unverified CLI reference ${link}`);
      if (upstreamLinks.has(link)) foundUpstream.add(link);
    }
    return;
  }

  const [path, anchor] = link.split('#');
  const target = path ? resolve(root, dirname(file), path) : resolve(root, file);
  const localPath = relative(root, target);
  if (localPath.startsWith('..') || isAbsolute(localPath) || !statSync(target, { throwIfNoEntry: false })?.isFile()) {
    failures.push(`${file}: missing local link ${link}`);
    return;
  }

  if (anchor) {
    const headings = [...read(localPath).matchAll(/^#{1,6} (.+)$/gm)];
    check(headings.some((heading) => headingId(heading[1]) === anchor), `${file}: missing heading ${link}`);
  }
}

for (const [file, content] of files) {
  for (const [, link] of content.matchAll(/\]\(([^)\s]+)\)/g)) checkLink(file, link);
  for (const [, ref] of content.matchAll(/github\.com\/alswl\/excalidraw-room-go\/cmd\/excalidraw-cli@([^\s`"]+)/g)) {
    check(ref === version, `${file}: install uses ${ref}; expected ${version}`);
  }
  for (const [, ref] of content.matchAll(/\bgit clone --branch (\S+) .*excalidraw-room-go\.git/g)) {
    check(ref === version, `${file}: checkout uses ${ref}; expected ${version}`);
  }
  const versions = content.match(/\bv\d+\.\d+\.\d+\b/g) ?? [];
  check(versions.every((ref) => ref === version || ref === 'v3.0.6'), `${file}: inconsistent CLI release`);
}
for (const link of upstreamLinks) {
  check(foundUpstream.has(link), `Missing expected CLI reference ${link}`);
}

if (failures.length) {
  for (const failure of failures) console.error(failure);
  process.exitCode = 1;
} else {
  console.log(`Checked CLI installation and documentation references for ${version}.`);
}
