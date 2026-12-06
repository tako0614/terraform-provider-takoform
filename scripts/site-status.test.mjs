import { describe, expect, test } from "bun:test";
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  cpSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  statSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";

import {
  SITE_STATUS_PUBLISHED_PATH,
  SITE_STATUS_REPOSITORY_PATH,
  verifySiteStatusDocument,
} from "./site-status.mjs";
import {
  publishedProviderInstallDocStatusIssues,
  PUBLISHED_INSTALL_PROSE,
  provider5TagDocIssues,
  publishedProviderTagDocIssues,
  releaseTargetTagDocIssues,
  stalePublishedProviderStatus,
} from "./provider-published-docs.mjs";
import {
  CURRENT_FAMILY_INDEX,
  FAMILY_CANDIDATE_SET,
  RELEASE_VERSION,
  SITE_STATUS_DEPRECATED_FIELDS,
  SITE_STATUS_FIELDS,
  deriveSiteStatusFacts,
  deriveLatestPublishedV1Provider,
  prepareSiteStatus,
  renderSiteStatusDocument,
} from "../website/.vitepress/site-status.mjs";
import { validateProvider5Candidate } from "./provider5-candidate.mjs";

const repositoryRoot = path.resolve(import.meta.dirname, "..");

describe("published Provider documentation wording", () => {
  test("selected Provider 5 tag docs must contain v2 adoption and state boundaries", () => {
    const descriptor = read(repositoryRoot, RELEASE_VERSION);
    const candidate = validateProvider5Candidate(repositoryRoot);
    const source = [
      "## Provider 5.0.0",
      "Provider 5.0.0 uses takoform.com/v1.",
      `Exact Form URL: ${candidate.forms[0].formURL}`,
      "Provider 4 state is not automatically translated to Provider 5.",
      'version = "~> 5.0"',
      `resource "${candidate.forms[0].resourceType}" "example" {}`,
      "git checkout --detach v5.0.0",
      "## Verify the release",
      "git checkout --detach v4.1.0",
    ].join("\n");
    expect(provider5TagDocIssues(source, descriptor, candidate)).toEqual([]);
    expect(publishedProviderTagDocIssues(source, "4.1.0")).toEqual([]);
    const subordinate = source.replace(
      "## Verify the release",
      "## Historical published Provider 4.1.0\n### Verify historical Provider 4.1.0",
    );
    expect(provider5TagDocIssues(subordinate, descriptor, candidate)).toEqual([]);
    expect(publishedProviderTagDocIssues(subordinate, "4.1.0")).toEqual([]);
    expect(publishedProviderTagDocIssues(subordinate.replace("git checkout --detach v4.1.0", "git checkout --detach v5.0.0"), "4.1.0"))
      .toContain("published Provider 4.1.0 docs check out v5.0.0 instead of v4.1.0");
    expect(provider5TagDocIssues(source.replace("git checkout --detach v5.0.0", "git checkout --detach v4.1.0"), descriptor, candidate))
      .toContain("release target 5.0.0 docs check out v4.1.0 instead of v5.0.0");
    expect(publishedProviderTagDocIssues(source.replace("git checkout --detach v4.1.0", "git checkout --detach v5.0.0"), "4.1.0"))
      .toContain("published Provider 4.1.0 docs check out v5.0.0 instead of v4.1.0");
    expect(provider5TagDocIssues(source.replace("Provider 5.0.0 uses", "The unpublished Provider 5.0.0 candidate uses"), descriptor, candidate))
      .toContain("release target 5.0.0 has stale unpublished provider status");
    for (const omitted of [
      "takoform.com/v1",
      candidate.forms[0].formURL,
      'version = "~> 5.0"',
      `resource "${candidate.forms[0].resourceType}" "example" {}`,
      "Provider 4 state is not automatically translated to Provider 5.",
    ]) {
      expect(provider5TagDocIssues(source.replace(omitted, ""), descriptor, candidate).length)
        .toBeGreaterThan(0);
    }
    expect(provider5TagDocIssues(source.replace("## Provider 5.0.0", "## Old Provider"), descriptor, candidate))
      .toContain("release target 5.0.0 docs omit a dedicated Provider 5.0.0 section");
    expect(provider5TagDocIssues(`${source}\n## Provider 5.0.0\n`, descriptor, candidate))
      .toContain("release target 5.0.0 docs duplicate the Provider 5.0.0 section");
  });

  test("provider tag workflow runs the public doc guard before tag evidence", () => {
    const workflow = readFileSync(
      path.join(repositoryRoot, ".github/workflows/provider-release-tag.yml"),
      "utf8",
    );
    const preflight = workflow.slice(
      workflow.indexOf("\n  candidate-preflight:\n"),
      workflow.indexOf("\n  tag:\n", workflow.indexOf("\njobs:\n")),
    );
    expect(preflight).toContain("bun scripts/check-public-surfaces.mjs");
    expect(preflight.indexOf("bun scripts/check-public-surfaces.mjs"))
      .toBeLessThan(preflight.indexOf("go -C cmd/provider-release run . build"));
  });

  test("release-target docs reject the stale tagged 4.1.0 wording before publication", () => {
    const taggedSource = [
      "The unpublished Provider 4.1.0 candidate adds token_file.",
      "Provider 4.0.0 remains the Registry-published static-token option.",
      "git checkout --detach v4.0.0",
    ].join("\n");
    expect(releaseTargetTagDocIssues(taggedSource, "4.1.0")).toEqual([
      "release target 4.1.0 has stale unpublished provider status",
      "release target 4.1.0 docs check out v4.0.0 instead of v4.1.0",
    ]);
    const neutralSource = [
      "Provider 4.1.0 adds token_file; availability is proven by Registry readback.",
      "git checkout --detach v4.1.0",
    ].join("\n");
    expect(releaseTargetTagDocIssues(neutralSource, "4.1.0")).toEqual([]);
    expect(releaseTargetTagDocIssues(
      "Provider 4.1.0 remains Registry-published history.\ngit checkout --detach v4.2.0",
      "4.2.0",
    )).toEqual([]);
  });

  test("rejects false unpublished status on every install landing and reference page", () => {
    expect(PUBLISHED_INSTALL_PROSE).toEqual([
      "README.md",
      "docs/index.md",
      "website/index.md",
      "website/ja/index.md",
      "website/docs/index.md",
      "website/ja/docs/index.md",
    ]);
    for (const relativePath of PUBLISHED_INSTALL_PROSE) {
      const sources = new Map(PUBLISHED_INSTALL_PROSE.map((path) => [path, "Provider 4.1.0 is Registry-published."]));
      sources.set(relativePath, "The unpublished Provider 4.1.0 candidate adds token_file.");
      expect(publishedProviderInstallDocStatusIssues(sources, "4.1.0")).toEqual([
        `${relativePath}: stale unpublished provider status`,
      ]);
      if (relativePath.startsWith("website/ja/")) {
        sources.set(relativePath, "Provider 4.1.0 は未公開です。");
        expect(publishedProviderInstallDocStatusIssues(sources, "4.1.0")).toEqual([
          `${relativePath}: stale unpublished provider status`,
        ]);
        sources.set(relativePath, "未公開の Provider 4.1.0 を使います。");
        expect(publishedProviderInstallDocStatusIssues(sources, "4.1.0")).toEqual([
          `${relativePath}: stale unpublished provider status`,
        ]);
      }
    }
  });

  test("rejects false unpublished status before or after the exact published version", () => {
    expect(stalePublishedProviderStatus("Provider 4.1.0 is unpublished.", "4.1.0")).toBe("stale unpublished provider status");
    expect(stalePublishedProviderStatus("The unpublished Provider 4.1.0 candidate adds token_file.", "4.1.0")).toBe("stale unpublished provider status");
    expect(stalePublishedProviderStatus("Provider 4.1.0 is not yet installable.", "4.1.0")).toBe("stale not-installable provider status");
    expect(stalePublishedProviderStatus("The unavailable Provider 4.1.0 release.", "4.1.0")).toBe("stale unpublished provider status");
  });

  test("does not conflate prior unpublished candidates with the published version", () => {
    expect(stalePublishedProviderStatus("The unpublished Provider 4.0.1 candidate remains history.", "4.1.0")).toBeNull();
    expect(stalePublishedProviderStatus("Provider 4.1.0 is Registry-published.", "4.1.0")).toBeNull();
  });
});

/**
 * fixture copies only the files the derivation and the gate read, so a test can
 * corrupt one of them without touching the working tree.
 */
function fixture(mutate) {
  const root = mkdtempSync(path.join(tmpdir(), "takoform-site-status-"));
  try {
    const currentFamilyIndex = JSON.parse(
      readFileSync(path.join(repositoryRoot, CURRENT_FAMILY_INDEX), "utf8"),
    );
    const release = read(repositoryRoot, RELEASE_VERSION);
    for (const relativePath of [
      RELEASE_VERSION,
      `release/candidates/provider-v${release.version}.json`,
      `release/candidates/provider-v${release.version}-form-identities.json`,
      "release/provider-release-identities.json",
      "release/provider-form-identities.json",
      "release/specification-releases.json",
      "spec/publication-blockers.json",
      FAMILY_CANDIDATE_SET,
      CURRENT_FAMILY_INDEX,
      ...currentFamilyIndex.families.map(({ candidateSet }) => candidateSet),
      SITE_STATUS_REPOSITORY_PATH,
      SITE_STATUS_PUBLISHED_PATH,
    ]) {
      cpSync(path.join(repositoryRoot, relativePath), path.join(root, relativePath));
    }
    return mutate(root);
  } finally {
    rmSync(root, { force: true, recursive: true });
  }
}

function rewriteIndexedFamilies(root, mutate) {
  const index = read(root, CURRENT_FAMILY_INDEX);
  for (const family of index.families) {
    const candidateSet = mutate(read(root, family.candidateSet));
    write(root, family.candidateSet, candidateSet);
    family.sha256 = createHash("sha256")
      .update(readFileSync(path.join(root, family.candidateSet)))
      .digest("hex");
  }
  write(root, CURRENT_FAMILY_INDEX, index);
}

function write(root, relativePath, document) {
  writeFileSync(
    path.join(root, relativePath),
    `${JSON.stringify(document, null, 2)}\n`,
  );
}

function read(root, relativePath) {
  return JSON.parse(readFileSync(path.join(root, relativePath), "utf8"));
}

describe("the committed status document", () => {
  test("states the repository's own facts in both copies", () => {
    expect(verifySiteStatusDocument(repositoryRoot)).toEqual([]);
  });

  test("records no commit, so a fresh build can reproduce it", () => {
    const document = read(repositoryRoot, SITE_STATUS_REPOSITORY_PATH);
    expect(Object.keys(document)).toEqual(SITE_STATUS_FIELDS);
    expect(document.sourceCommit).toBeUndefined();
  });

  test("publishes independent definition and package axes, and no family maturity", () => {
    const document = read(repositoryRoot, SITE_STATUS_REPOSITORY_PATH);
    // The family group carries no version (decision 0049), so there is no
    // group maturity to derive: the axes that remain are the Form's own
    // maturity, the package envelope's publication status, and the Host API
    // lane — each with its own source. A group maturity would have to be read
    // off a version string that no longer exists.
    expect(document.formFamilyCurrent).toBe("edge.forms.takoform.com");
    expect(document.formFamilyCurrent).not.toMatch(/\/v\d/u);
    expect(document.formFamilyMaturity).toBeUndefined();
    expect(document.formMaturity).toBe("experimental");
    expect(document.formPackagePublicationStatus).toBe("unpublished");
    expect(document.hostApiMaturity).toBe("stable");
    expect(document.hostApiMaturity).not.toBe(document.formMaturity);
    expect(document.hostApiPublicationStatus).toBe("unpublished-candidate");
    expect(document.specificationVersion).toBe("1.1");
    const specificationLedger = read(
      repositoryRoot,
      "release/specification-releases.json",
    );
    const expectedSpecificationStatus = specificationLedger.releases.some(
      (release) => release?.version === document.specificationVersion,
    )
      ? "released"
      : "candidate-open";
    expect(document.specificationReleaseStatus).toBe(
      expectedSpecificationStatus,
    );
    expect(document.currentFamilyIndex).toBe(CURRENT_FAMILY_INDEX);
    expect(document.currentFamilyCount).toBe(8);
    expect(document.currentFormCount).toBe(31);
    expect(document.providerPublished).toBe("4.1.0");
    expect(document.providerTarget).toBe("5.0.0");
    expect(document.providerTargetStatus).toBe("candidate-only");
    expect(document.edgePreviewProvider).toBe("5.0.0-candidate-only");
    expect(document.formPackageStatus).toBe(
      document.formPackagePublicationStatus,
    );
    expect(document.edgeFamilyStatus).toBe(
      document.formPackagePublicationStatus,
    );
    expect(Object.keys(SITE_STATUS_DEPRECATED_FIELDS)).toEqual([
      "providerCurrent",
      "edgePreviewProvider",
      "edgeFamilyStatus",
      "formPackageStatus",
      "formFamilyCurrent",
      "candidateSetDigest",
      "openPublicationBlockers",
    ]);
  });

  test("keeps website navigation on the publisher Form surface and off withdrawn labels", () => {
    const config = readFileSync(
      path.join(repositoryRoot, "website/.vitepress/config.mts"),
      "utf8",
    );
    expect(config).toContain("https://takoform.com/en/host-api/");
    expect(config).toContain("Provider 5 · Takoform v1 · 18 resources");
    expect(config).toContain("/docs/resources/container.html");
    expect(config).toContain("v3 to v4 publisher-set migration");
    expect(config).not.toContain("Specification 1.0 candidate / Host API v1");
    expect(config).not.toContain("Specification 1.1 candidate");
    expect(config).not.toContain("Function endpoint");
    expect(config).not.toContain("Container service");
    expect(config).not.toContain('link: "/spec/');
    expect(config).not.toContain('link: "/proposals/');
  });

  test("separates external Form publication from the embedded candidate snapshot", () => {
    const publicFormsCommit =
      "3231633605b737ce5279d7fc020b4780568e7091";
    const versions = readFileSync(
      path.join(repositoryRoot, "website/docs/versions.md"),
      "utf8",
    );
    expect(versions).toContain(publicFormsCommit);
    expect(versions).toContain("Embedded Edge candidate snapshot");
    expect(versions).toContain("not publication evidence");

    const footer = readFileSync(
      path.join(
        repositoryRoot,
        "website/.vitepress/theme/components/SiteFooter.vue",
      ),
      "utf8",
    );
    expect(footer).toContain("Provider {{ status.providerPublished }}");
    expect(footer).not.toContain("API/Core 1.0.1");
    expect(footer).not.toContain("status.currentFormCount");
    expect(footer).toContain("/docs/versions.html");
    expect(footer).not.toMatch(/W09|package status|takoform-site|distribution/i);
  });

  test("keeps every live status owner on the independent current identities", () => {
    const security = readFileSync(
      path.join(repositoryRoot, "SECURITY.md"),
      "utf8",
    );
    expect(security).toContain(
      "Provider `v4.1.0` is the current\nRegistry-published typed client",
    );
    expect(security).not.toContain(
      "Provider `v3.0.0` is the current\nRegistry-published typed client",
    );

    const migration = readFileSync(
      path.join(repositoryRoot, "release/migrations/v1-to-v2.md"),
      "utf8",
    );
    expect(migration).toContain("Provider 4.1.0 is the\ncurrent published provider");
    expect(migration).not.toContain(
      "Provider 3.0.0 is the\ncurrent published provider",
    );

    for (const relativePath of ["website/index.md", "website/ja/index.md"]) {
      const page = readFileSync(path.join(repositoryRoot, relativePath), "utf8");
      expect(page).toContain("**4.1.0**");
      expect(page).toContain("forms.takoform.com/v1");
      expect(page).toContain("takoform.com/v1");
      expect(page).toContain("/docs/reference.html");
      expect(page).not.toContain("Specification 1.1 candidate / Host API v1");
    }

    const versions = readFileSync(
      path.join(repositoryRoot, "website/docs/versions.md"),
      "utf8",
    );
    expect(versions).toContain("Provider version selects a client schema");
    expect(versions).toContain("Host API versions have their own owners");
    expect(versions).toContain("definitionVersion");

    const decision = readFileSync(
      path.join(
        repositoryRoot,
        "spec/decisions/0057-specification-1-1-compatibility-and-independent-identities.md",
      ),
      "utf8",
    );
    expect(decision).toContain(
      "every published Provider identity from 1.0.1 through\n3.0.0 remains `retained`",
    );
    expect(decision).not.toContain(
      "withdrawn lanes and old Provider identities remain",
    );
  });

  test("is byte-identical in the source and the published copy", () => {
    expect(
      readFileSync(path.join(repositoryRoot, SITE_STATUS_REPOSITORY_PATH)).equals(
        readFileSync(path.join(repositoryRoot, SITE_STATUS_PUBLISHED_PATH)),
      ),
    ).toBe(true);
  });
});

describe("read-only site status preparation", () => {
  test("fails closed for invalid snapshot flag values", () => {
    for (const value of ["", "0", "true"]) {
      expect(() =>
        execFileSync(
          process.execPath,
          ["-e", 'import("./website/.vitepress/config.mts")'],
          {
            cwd: repositoryRoot,
            env: {
              ...process.env,
              TAKOFORM_WEBSITE_SNAPSHOT_READ_ONLY: value,
            },
            stdio: "pipe",
          },
        ),
      ).toThrow(
        'TAKOFORM_WEBSITE_SNAPSHOT_READ_ONLY must be exactly "1" when set',
      );
    }
  });

  test("leaves committed bytes and stat metadata unchanged", () => {
    fixture((root) => {
      const statusPath = path.join(root, SITE_STATUS_REPOSITORY_PATH);
      const beforeBytes = readFileSync(statusPath);
      const stableStat = () => {
        const stats = statSync(statusPath, { bigint: true });
        return {
          mode: stats.mode,
          size: stats.size,
          mtimeNs: stats.mtimeNs,
          ctimeNs: stats.ctimeNs,
        };
      };
      const beforeStat = stableStat();

      const facts = prepareSiteStatus(path.join(root, "website"), {
        write: false,
      });

      const afterStat = stableStat();
      const afterBytes = readFileSync(statusPath);
      expect(afterBytes.equals(beforeBytes)).toBe(true);
      expect(afterBytes.toString("utf8")).toBe(renderSiteStatusDocument(facts));
      expect(afterStat).toEqual(beforeStat);
    });
  });

  test("rejects stale committed bytes without replacing them", () => {
    fixture((root) => {
      const statusPath = path.join(root, SITE_STATUS_REPOSITORY_PATH);
      const staleBytes = Buffer.concat([
        readFileSync(statusPath),
        Buffer.from("stale\n"),
      ]);
      writeFileSync(statusPath, staleBytes);

      expect(() =>
        prepareSiteStatus(path.join(root, "website"), { write: false }),
      ).toThrow(/is stale: committed bytes do not match/);
      expect(readFileSync(statusPath).equals(staleBytes)).toBe(true);
    });
  });

  test("rejects a missing committed status document", () => {
    fixture((root) => {
      const statusPath = path.join(root, SITE_STATUS_REPOSITORY_PATH);
      rmSync(statusPath);

      expect(() =>
        prepareSiteStatus(path.join(root, "website"), { write: false }),
      ).toThrow(/is missing or unreadable in read-only mode/);
    });
  });

  test("an isolated website copy retains the committed status without root imports", () => {
    fixture((root) => {
      const before = readFileSync(path.join(root, SITE_STATUS_REPOSITORY_PATH));
      rmSync(path.join(root, "release"), { recursive: true });
      const facts = prepareSiteStatus(path.join(root, "website"));
      expect(renderSiteStatusDocument(facts)).toBe(before.toString("utf8"));
      expect(readFileSync(path.join(root, SITE_STATUS_REPOSITORY_PATH)).equals(before)).toBe(true);
    });
  });
});

describe("Provider target and Registry publication derivation", () => {
  function appendV5Readback(root, patch = () => {}) {
    const ledgerPath = "release/provider-release-identities.json";
    const ledger = read(root, ledgerPath);
    const entry = structuredClone(ledger.entries.find((candidate) => candidate.version === "4.1.0"));
    entry.version = "5.0.0";
    entry.tag = "v5.0.0";
    entry.tagObject = "5".repeat(40);
    entry.commit = "6".repeat(40);
    entry.registryReadback.githubRelease.url =
      "https://github.com/tako0614/terraform-provider-takoform/releases/tag/v5.0.0";
    entry.registryReadback.registry.downloadUrl =
      "https://registry.terraform.io/v1/providers/tako0614/takoform/5.0.0/download/linux/amd64";
    entry.registryReadback.installation.providerVersion = "5.0.0";
    entry.registryReadback.installation.resourceSchemaCount = 18;
    patch(entry);
    ledger.entries.push(entry);
    write(root, ledgerPath, ledger);
  }

  test("a verified v5 Registry readback advances latest Provider without changing the v1 roster", () => {
    const result = fixture((root) => {
      appendV5Readback(root);
      return {
        facts: deriveSiteStatusFacts(root),
        v1: deriveLatestPublishedV1Provider(root),
      };
    });
    expect(result.facts.providerPublished).toBe("5.0.0");
    expect(result.facts.providerTargetStatus).toBe("registry-published");
    expect(result.v1.version).toBe("4.1.0");
    expect(result.v1.formRoster.portableApiVersion).toBe("forms.takoform.com/v1");
    expect(result.v1.formRoster.forms).toHaveLength(17);
  });

  test("future v5 publication checks v5 status prose while retaining the v4 verification section", () => {
    const { facts, v1 } = fixture((root) => {
      appendV5Readback(root);
      return { facts: deriveSiteStatusFacts(root), v1: deriveLatestPublishedV1Provider(root) };
    });
    const docs = readFileSync(path.join(repositoryRoot, "docs/index.md"), "utf8");
    expect(publishedProviderTagDocIssues(docs, v1.version)).toEqual([]);
    expect(publishedProviderTagDocIssues(docs, facts.providerPublished))
      .toContain("published Provider 5.0.0 docs check out v4.1.0 instead of v5.0.0");
    const sources = new Map(PUBLISHED_INSTALL_PROSE.map((relativePath) => [
      relativePath, "Provider 5.0.0 availability is verified by Registry readback. Provider 4.1.0 is retained history.",
    ]));
    expect(publishedProviderInstallDocStatusIssues(sources, facts.providerPublished)).toEqual([]);
    sources.set("docs/index.md", "Provider 5.0.0 is an unpublished candidate.");
    expect(publishedProviderInstallDocStatusIssues(sources, facts.providerPublished))
      .toEqual(["docs/index.md: stale unpublished provider status"]);
  });

  test("published v5 refuses malformed proof, URL roster, or schema count without v4 fallback", () => {
    for (const patch of [
      (entry) => { entry.registryReadback.registry.downloadUrl = "https://invalid.example/5.0.0"; },
      (entry) => { entry.registryReadback.installation.resourceSchemaCount = 19; },
      (entry) => { entry.registryReadback.installation.schemaSha256 = "bad"; },
    ]) {
      expect(() => fixture((root) => {
        appendV5Readback(root, patch);
        return deriveSiteStatusFacts(root);
      })).toThrow();
    }
    expect(() => fixture((root) => {
      appendV5Readback(root);
      const pathToCandidate = "release/candidates/provider-v5.0.0-form-identities.json";
      const candidate = read(root, pathToCandidate);
      candidate.forms.pop();
      write(root, pathToCandidate, candidate);
      return deriveSiteStatusFacts(root);
    })).toThrow(/exact 18-URL Provider 5\.0\.0 candidate contract/u);
    expect(() => fixture((root) => {
      appendV5Readback(root);
      const pathToCandidate = "release/candidates/provider-v5.0.0-form-identities.json";
      const candidate = read(root, pathToCandidate);
      const queue = candidate.forms.find((form) => form.resourceType === "takoform_at_least_once_queue");
      queue.formURL = queue.formURL.replace("1.0.0/", "1.0.1/");
      write(root, pathToCandidate, candidate);
      return deriveSiteStatusFacts(root);
    })).toThrow(/exact 18-URL Provider 5\.0\.0 candidate contract/u);
  });

  test("a descriptor alone does not promote published availability", () => {
    const facts = fixture((root) => {
      const ledgerPath = "release/provider-release-identities.json";
      const ledger = read(root, ledgerPath);
      ledger.entries = ledger.entries.filter((entry) => entry.version !== "4.1.0");
      write(root, ledgerPath, ledger);
      return deriveSiteStatusFacts(root);
    });
    expect(facts.providerTarget).toBe("5.0.0");
    expect(facts.providerTargetStatus).toBe("candidate-only");
    expect(facts.providerPublished).toBe("4.0.0");
    expect(facts.providerCurrent).toBe("4.0.0");
  });

  test("the retained Registry readback does not promote the v5 target", () => {
    const facts = fixture((root) => deriveSiteStatusFacts(root));
    expect(facts.providerTarget).toBe("5.0.0");
    expect(facts.providerPublished).toBe("4.1.0");
    expect(facts.providerTargetStatus).toBe("candidate-only");
    expect(facts.edgePreviewProvider).toBe("5.0.0-candidate-only");
  });

  test("an incomplete new readback cannot silently fall back to the old release", () => {
    for (const registryReadback of [null, {}]) {
      expect(() => fixture((root) => {
        const ledgerPath = "release/provider-release-identities.json";
        const ledger = read(root, ledgerPath);
        ledger.entries = ledger.entries.filter((entry) => entry.version !== "4.1.0");
        ledger.entries.push({ version: "4.1.0", tag: "v4.1.0", registryReadback });
        write(root, ledgerPath, ledger);
        return deriveSiteStatusFacts(root);
      })).toThrow("Provider 4.1.0 Registry readback is incomplete");
    }
  });

  test("duplicate published identities are refused", () => {
    expect(() => fixture((root) => {
      const ledgerPath = "release/provider-release-identities.json";
      const ledger = read(root, ledgerPath);
      ledger.entries.push(structuredClone(ledger.entries.at(-1)));
      write(root, ledgerPath, ledger);
      return deriveSiteStatusFacts(root);
    })).toThrow("duplicate Provider version");
  });

  test("target identity is validated before deriving candidate paths", () => {
    for (const patch of [
      { version: "4.0.01" },
      { version: "4.0.1\n" },
      { version: "4.0.1-rc.1" },
      { version: "4.0.1+build" },
      { version: "../4.0.1" },
      { version: "6.0.0" },
      { tag: "v4.0.0" },
      { publicationStatus: "registry-published" },
    ]) {
      expect(() => fixture((root) => {
        write(root, RELEASE_VERSION, { ...read(root, RELEASE_VERSION), ...patch });
        return deriveSiteStatusFacts(root);
      })).toThrow("expected an exact stable Provider 4 or 5 version");
    }
  });

  test("current and candidate descriptors must be byte-identical", () => {
    expect(() => fixture((root) => {
      const release = read(root, RELEASE_VERSION);
      writeFileSync(
        path.join(root, `release/candidates/provider-v${release.version}.json`),
        JSON.stringify(release),
      );
      return deriveSiteStatusFacts(root);
    })).toThrow("bytes differ from release/candidates/provider-v5.0.0.json");
  });
});

describe("Specification release status derivation", () => {
  test("an empty receipt ledger is candidate-open", () => {
    const status = fixture((root) => {
      const ledger = read(root, "release/specification-releases.json");
      ledger.releases = [];
      write(root, "release/specification-releases.json", ledger);
      return deriveSiteStatusFacts(root);
    });
    expect(status.specificationReleaseStatus).toBe("candidate-open");
    expect(status.hostApiPublicationStatus).toBe("unpublished-candidate");
  });

  test("an exact 1.1 receipt changes only the Specification status to released", () => {
    const status = fixture((root) => {
      const ledger = read(root, "release/specification-releases.json");
      ledger.releases = [{ version: "1.1" }];
      write(root, "release/specification-releases.json", ledger);
      return deriveSiteStatusFacts(root);
    });
    expect(status.specificationReleaseStatus).toBe("released");
    expect(status.hostApiPublicationStatus).toBe("unpublished-candidate");
    expect(status.formMaturity).toBe("experimental");
    expect(status.formPackagePublicationStatus).toBe("unpublished");
    expect(status.providerTargetStatus).toBe("candidate-only");
  });
});

describe("the gate refuses", () => {
  test("an incomplete current Provider Registry readback", () => {
    const failures = fixture((root) => {
      const ledger = read(root, "release/provider-release-identities.json");
      const current = ledger.entries.find((entry) => entry.version === "4.1.0");
      current.registryReadback.installation.resourceSchemaCount = 30;
      write(root, "release/provider-release-identities.json", ledger);
      return verifySiteStatusDocument(root);
    });
    expect(
      failures.some((failure) =>
        failure.includes("Registry schema count differs from its published v1 FormRef roster"),
      ),
    ).toBe(true);
  });

  test("a published copy that disagrees with the repository", () => {
    const failures = fixture((root) => {
      const document = read(root, SITE_STATUS_PUBLISHED_PATH);
      write(root, SITE_STATUS_PUBLISHED_PATH, {
        ...document,
        openPublicationBlockers: document.openPublicationBlockers + 1,
      });
      return verifySiteStatusDocument(root);
    });
    expect(
      failures.some(
        (failure) =>
          failure.startsWith(`${SITE_STATUS_PUBLISHED_PATH}: openPublicationBlockers`) &&
          failure.includes("but the repository derives"),
      ),
    ).toBe(true);
  });

  test("a published copy that differs from the source copy", () => {
    const failures = fixture((root) => {
      const document = read(root, SITE_STATUS_PUBLISHED_PATH);
      // Same facts, different bytes: the build never emits this.
      writeFileSync(
        path.join(root, SITE_STATUS_PUBLISHED_PATH),
        `${JSON.stringify(document)}\n`,
      );
      return verifySiteStatusDocument(root);
    });
    expect(failures).toContain(
      `${SITE_STATUS_PUBLISHED_PATH}: bytes differ from ${SITE_STATUS_REPOSITORY_PATH}; ` +
        "the served copy is not the one the build produced; run bun run website:build",
    );
  });

  test("a document that carries a commit id again", () => {
    const failures = fixture((root) => {
      for (const relativePath of [
        SITE_STATUS_REPOSITORY_PATH,
        SITE_STATUS_PUBLISHED_PATH,
      ]) {
        write(root, relativePath, {
          sourceCommit: "0".repeat(40),
          ...read(root, relativePath),
        });
      }
      return verifySiteStatusDocument(root);
    });
    expect(
      failures.some(
        (failure) =>
          failure.startsWith(`${SITE_STATUS_PUBLISHED_PATH}: fields are sourceCommit,`) &&
          failure.includes(`want exactly ${SITE_STATUS_FIELDS.join(", ")} in that order`),
      ),
    ).toBe(true);
  });

  test("a missing published copy", () => {
    const failures = fixture((root) => {
      rmSync(path.join(root, SITE_STATUS_PUBLISHED_PATH));
      return verifySiteStatusDocument(root);
    });
    expect(failures).toContain(
      `${SITE_STATUS_PUBLISHED_PATH}: missing; run bun run website:build`,
    );
  });

  test("a providerPublished that contradicts the readback-backed derivation", () => {
    // providerPublished derives from the append-only registryReadback entries
    // in release/provider-release-identities.json; a document claiming another
    // version disagrees with that derivation and fails.
    const failures = fixture((root) => {
      for (const relativePath of [
        SITE_STATUS_REPOSITORY_PATH,
        SITE_STATUS_PUBLISHED_PATH,
      ]) {
        const document = read(root, relativePath);
        write(root, relativePath, { ...document, providerPublished: "9.9.9" });
      }
      return verifySiteStatusDocument(root);
    });
    for (const relativePath of [
      SITE_STATUS_REPOSITORY_PATH,
      SITE_STATUS_PUBLISHED_PATH,
    ]) {
      expect(
        failures.some(
          (failure) =>
            failure.startsWith(`${relativePath}: providerPublished`) &&
            failure.includes('"9.9.9"'),
        ),
      ).toBe(true);
    }
  });

  test("refuses a document that reintroduces a family maturity axis", () => {
    const failures = fixture((root) => {
      for (const relativePath of [
        SITE_STATUS_REPOSITORY_PATH,
        SITE_STATUS_PUBLISHED_PATH,
      ]) {
        const document = read(root, relativePath);
        write(root, relativePath, {
          ...document,
          formFamilyMaturity: "beta",
        });
      }
      return verifySiteStatusDocument(root);
    });
    // Before decision 0049 this was guarded by a bespoke rule naming the two
    // fields it knew could be confused. The exact-field-set rule is the
    // stronger one and needs no such list: an axis with no derivation cannot
    // appear in the document at all, whatever it is called.
    expect(
      failures.filter((failure) => failure.includes("want exactly")),
    ).toHaveLength(2);
    for (const failure of failures) {
      expect(failure).toContain("formFamilyMaturity");
    }
  });
});

describe("the derivation", () => {
  test("depends on nothing but committed bytes", () => {
    const first = deriveSiteStatusFacts(repositoryRoot);
    const second = deriveSiteStatusFacts(repositoryRoot);
    expect(first).toEqual(second);
    expect(Object.keys(first)).toEqual(SITE_STATUS_FIELDS);
  });

  test("follows the candidate set's bytes", () => {
    const changed = fixture((root) => {
      rewriteIndexedFamilies(root, (candidateSet) => ({
        ...candidateSet,
        publicationStatus: "still-unpublished",
      }));
      return deriveSiteStatusFacts(root);
    });
    expect(changed.formMaturity).toBe("experimental");
    expect(changed.formPackagePublicationStatus).toBe("still-unpublished");
    expect(changed.formPackageStatus).toBe("still-unpublished");
    expect(changed.edgeFamilyStatus).toBe("still-unpublished");
    expect(changed.candidateSetDigest).not.toBe(
      deriveSiteStatusFacts(repositoryRoot).candidateSetDigest,
    );
  });

  test("rejects a candidate set that relabels definitions outside Experimental", () => {
    expect(() =>
      fixture((root) => {
        rewriteIndexedFamilies(root, (candidateSet) => ({
          ...candidateSet,
          formMaturity: "beta",
        }));
        return deriveSiteStatusFacts(root);
      }),
    ).toThrow("current Form definitions must be experimental");
  });
});
