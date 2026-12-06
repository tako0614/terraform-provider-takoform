#!/usr/bin/env bun

// sync-website-docs.mjs — projects the canonical generated provider
// documentation and examples into the VitePress site so the docs live in the
// same project instead of linking out to GitHub.
//
//   bun run sync:website-docs --write   # copy canonical docs into the site
//   bun run sync:website-docs --check   # verify the committed copies match
//
// Resource copies are byte-identical. Editorial guides rewrite links to the
// matching site routes; the Japanese guide lives under the Japanese locale.
// The check mode is also exercised by check-public-surfaces.mjs.
//
// Naming note: `sync-website-spec.mjs` projects the canonical provider
// reference `docs/index.md` to `website/docs/reference.md`, because the site's `/docs/` index
// (`website/docs/index.md`) is a separate hand-written quick-start page that
// is NOT a projection of `docs/index.md`. Keep those two pages distinct:
// edit the canonical `docs/` tree for reference content and the
// `website/docs/index.md` page for the quick-start surface.

import { mkdirSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const mode = process.argv.slice(2).join(" ");
if (mode !== "--write" && mode !== "--check") {
  process.stderr.write("usage: bun scripts/sync-website-docs.mjs --write|--check\n");
  process.exit(1);
}

const repositoryRoot = path.resolve(
  path.dirname(fileURLToPath(import.meta.url)),
  "..",
);
const resourceDocs = readdirSync(
  path.join(repositoryRoot, "docs", "resources"),
  { withFileTypes: true },
)
  .filter((entry) => entry.isFile() && entry.name.endsWith(".md"))
  .map((entry) => entry.name)
  .sort();

const exampleResourceDirs = readdirSync(
  path.join(repositoryRoot, "examples", "resources"),
  { withFileTypes: true },
)
  .filter((entry) => entry.isDirectory() && entry.name.startsWith("takoform_"))
  .map((entry) => entry.name)
  .sort();

const projections = [
  ...[
    "getting-started.md",
    "ja/getting-started.md",
  ].map((name) => ({
    canonical: path.join(repositoryRoot, "docs", name),
    site: name === "ja/getting-started.md"
      ? path.join(repositoryRoot, "website", "ja", "docs", "getting-started.md")
      : path.join(repositoryRoot, "website", "docs", name),
  })),
  {
    canonical: path.join(repositoryRoot, "examples", "getting-started", "main.tf"),
    site: path.join(repositoryRoot, "website", "static", "examples", "getting-started", "main.tf"),
  },
  {
    canonical: path.join(
      repositoryRoot,
      "examples",
      "native-provider-composition",
      "main.tf",
    ),
    site: path.join(
      repositoryRoot,
      "website",
      "static",
      "examples",
      "native-provider-composition",
      "main.tf",
    ),
  },
  {
    canonical: path.join(
      repositoryRoot,
      "examples",
      "multi-provider-composition",
      "main.tf",
    ),
    site: path.join(
      repositoryRoot,
      "website",
      "static",
      "examples",
      "multi-provider-composition",
      "main.tf",
    ),
  },
  ...resourceDocs.map((name) => ({
    canonical: path.join(repositoryRoot, "docs", "resources", name),
    site: path.join(repositoryRoot, "website", "docs", "resources", name),
  })),
  ...exampleResourceDirs.map((dirName) => ({
    canonical: path.join(
      repositoryRoot,
      "examples",
      "resources",
      dirName,
      "resource.tf",
    ),
    site: path.join(
      repositoryRoot,
      "website",
      "static",
      "examples",
      "resources",
      dirName,
      "resource.tf",
    ),
  })),
];

const siteRoutes = new Map(projections.map(({ canonical, site }) => [
  canonical,
  "/" + path.relative(path.join(repositoryRoot, "website"), site)
    .split(path.sep).join("/").replace(/^static\//, ""),
]));
siteRoutes.set(path.join(repositoryRoot, "docs", "index.md"), "/docs/reference.md");

function projectedBytes({ canonical }) {
  const bytes = readFileSync(canonical);
  if (!canonical.endsWith(".md") || path.dirname(canonical).endsWith(`${path.sep}resources`)) {
    return bytes;
  }
  const rewritten = bytes.toString("utf8").replace(
    /(\[[^\]]*\])\(([^)\s]+)\)/g,
    (match, label, target) => {
      if (/^(?:[a-z]+:|\/|#)/i.test(target)) return match;
      const [file, fragment] = target.split("#", 2);
      const route = siteRoutes.get(path.resolve(path.dirname(canonical), file));
      return route === undefined ? match : `${label}(${route}${fragment === undefined ? "" : `#${fragment}`})`;
    },
  );
  return Buffer.from(rewritten, "utf8");
}

// The projection is a MIRROR, not an append: these site trees hold
// projected files and nothing else. Copying alone cannot express that, so a
// canonical file that goes away — a resource document whose resource was
// withdrawn, for example — would otherwise leave an orphan the site keeps
// serving and no gate can see. --write prunes those; --check reports them.
const mirroredTrees = [
  path.join(repositoryRoot, "website", "docs", "resources"),
  path.join(repositoryRoot, "website", "docs", "data-sources"),
  path.join(repositoryRoot, "website", "static", "examples", "resources"),
  path.join(repositoryRoot, "website", "static", "examples", "data-sources"),
];

function siteFiles(directory) {
  let entries;
  try {
    entries = readdirSync(directory, { withFileTypes: true });
  } catch {
    return [];
  }
  const files = [];
  for (const entry of entries.sort((left, right) => left.name.localeCompare(right.name))) {
    const entryPath = path.join(directory, entry.name);
    if (entry.isDirectory()) {
      files.push(...siteFiles(entryPath));
    } else {
      files.push(entryPath);
    }
  }
  return files;
}

function orphanedSiteFiles() {
  const projected = new Set(projections.map(({ site }) => site));
  const orphans = [];
  for (const tree of mirroredTrees) {
    for (const file of siteFiles(tree)) {
      if (!projected.has(file)) {
        orphans.push(file);
      }
    }
  }
  return orphans;
}

if (mode === "--write") {
  for (const projection of projections) {
    const { site } = projection;
    mkdirSync(path.dirname(site), { recursive: true });
    writeFileSync(site, projectedBytes(projection));
  }
  for (const orphan of orphanedSiteFiles()) {
    rmSync(orphan);
    // An example projection owns its whole takoform_<name> directory, so the
    // now-empty directory is removed with the file it held.
    const parent = path.dirname(orphan);
    if (!mirroredTrees.includes(parent) && readdirSync(parent).length === 0) {
      rmSync(parent, { recursive: true });
    }
    process.stdout.write(`pruned ${path.relative(repositoryRoot, orphan)}\n`);
  }
  for (const { canonical, site } of projections) {
    process.stdout.write(
      `${path.relative(repositoryRoot, canonical)} -> ${path.relative(repositoryRoot, site)}\n`,
    );
  }
  process.exit(0);
}

const drift = [];
for (const { canonical, site } of projections) {
  let expected;
  let actual;
  try {
    expected = projectedBytes({ canonical, site });
  } catch (error) {
    drift.push(`${path.relative(repositoryRoot, canonical)}: canonical missing (${error.message})`);
    continue;
  }
  try {
    actual = readFileSync(site);
  } catch (error) {
    drift.push(`${path.relative(repositoryRoot, site)}: site copy missing (${error.message})`);
    continue;
  }
  if (!expected.equals(actual)) {
    drift.push(`${path.relative(repositoryRoot, site)}: drifted from canonical`);
  }
}
for (const orphan of orphanedSiteFiles()) {
  drift.push(
    `${path.relative(repositoryRoot, orphan)}: projects no canonical file (orphaned copy)`,
  );
}
if (drift.length > 0) {
  for (const line of drift) process.stderr.write(`- ${line}\n`);
  throw new Error(
    "website docs projection is stale; run bun run sync:website-docs --write",
  );
}
process.stdout.write(
  `website docs projection OK: ${projections.length} canonical files reproduced, no orphaned copies\n`,
);
