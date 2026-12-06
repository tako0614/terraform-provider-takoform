// site-status.mjs — the one derivation of the Provider/Host/Form compatibility
// projection used by public surfaces. The document intentionally retains the
// W09 site-status@v4 shape; its Specification and Host publication fields are
// historical compatibility metadata, not current API/Core authority.
//
// Two callers share this module so no surface can hand-maintain a fact the
// repository already knows:
//
//   - website/.vitepress/config.mts writes /.well-known/takoform-site.json at
//     build time and puts the same facts into themeConfig, so the footer is
//     static HTML rather than a second copy of the numbers;
//   - scripts/site-status.mjs re-derives them in the gate and refuses a
//     committed document that disagrees with the repository.
//
// The document records no commit, and that is a decision rather than an
// omission.
//
// A commit id inside the published tree can only be one of two things. If it
// is written when the tree is committed, it names the parent — the commit that
// carries the bytes does not exist while they are produced — so the one link a
// reader would use to reproduce the bytes points at a tree that cannot produce
// them. If instead the deploy stamped it, the value would be right but the
// byte would be one no reviewer read and no checkout reproduces, and
// scripts/check-website-dist.mjs would then be comparing a document production
// does not serve. Both defeat the purpose of recording provenance at all.
//
// So every field here is a pure function of committed repository bytes, and
// the whole published tree is therefore reproducible from the commit that
// carries it: scripts/check-website-dist.mjs proves a fresh build reproduces
// it. The commit is recorded where a commit can be true — the takoform-website
// Worker version message (`takoform.com <commit>`), which scripts/deploy.mjs
// writes, verifies on upload, and reads back with an ancestor check on the
// next deploy, alongside the per-asset digests in its deploy result.
//
// This file lives under website/ rather than scripts/ on purpose. The deploy
// path re-derives the committed site from a copy that contains only
// package.json, bun.lock, scripts/check-website-dist.mjs and website/, with no
// repository root and no Git metadata. There, deriveSiteStatus finds no root
// and the committed document stands unchanged, which is exactly right: that
// copy is frozen at one commit and has nothing newer to say.

import { createHash } from "node:crypto";
import {
  existsSync,
  mkdirSync,
  readFileSync,
  writeFileSync,
} from "node:fs";
import path from "node:path";

export const SITE_STATUS_ROUTE = "/.well-known/takoform-site.json";
export const SITE_STATUS_SITE_PATH = "static/.well-known/takoform-site.json";
export const SITE_STATUS_REPOSITORY_PATH =
  "website/static/.well-known/takoform-site.json";
// The build output copy is the one production actually serves. VitePress
// copies static/ verbatim into public/, so the two must be byte-identical.
export const SITE_STATUS_PUBLISHED_PATH =
  "website/public/.well-known/takoform-site.json";

export const FAMILY_CANDIDATE_SET =
  "forms/candidates/edge.forms.takoform.com/candidate-set.json";
export const CURRENT_FAMILY_INDEX =
  "forms/candidates/current-family-index.json";
const BLOCKER_LEDGER = "spec/publication-blockers.json";
export const RELEASE_VERSION = "release/version.json";
const PROVIDER_RELEASE_IDENTITIES = "release/provider-release-identities.json";
const PROVIDER_FORM_IDENTITIES = "release/provider-form-identities.json";
const PROVIDER_V1_API = "forms.takoform.com/v1";
const PROVIDER_V5_API = "takoform.com/v1";
// Exact published Edge Form 1.0.0 URL roster from the v5 publisher object,
// independently pinned by scripts/provider5-candidate.mjs before any release build.
const PROVIDER_V5_URL_ROSTER_SHA256 =
  "a30833c796c51d4bee19891cab03266cb1169ef52d89d20322c05ad3acfcbeaf";
const SPECIFICATION_RELEASES = "release/specification-releases.json";

export const SITE_STATUS_FIELDS = [
  // Keep the v1 field prefix byte/order-compatible for tolerant existing
  // readers. New readers should use the explicit axes below.
  "providerCurrent",
  "edgePreviewProvider",
  "edgeFamilyStatus",
  "candidateSetDigest",
  "openPublicationBlockers",
  "format",
  "providerPublished",
  "providerTarget",
  "providerTargetStatus",
  "hostApiCurrent",
  "hostApiMaturity",
  "formFamilyCurrent",
  "formPackageApiCurrent",
  "formPackageStatus",
  "currentFormCount",
  // Canonical current-lane axes. These are appended so readers that only
  // understand the original v2 prefix keep receiving the same keys/order.
  "formMaturity",
  "formPackagePublicationStatus",
  // The retained W09 Specification receipt and Provider compatibility corpus
  // are appended so the original Provider/Edge prefix remains tolerant-reader
  // compatible. These fields are not a current release/version axis.
  "specificationVersion",
  "specificationReleaseStatus",
  "currentFamilyIndex",
  "currentFamilyIndexDigest",
  "currentFamilyCount",
  "hostApiPublicationStatus",
];

// These names remain in the JSON document for tolerant, older readers. They
// are compatibility aliases or descriptor metadata, never publication or
// maturity authority. New code must use the explicit fields above.
export const SITE_STATUS_DEPRECATED_FIELDS = Object.freeze({
  providerCurrent: "alias of providerPublished",
  edgePreviewProvider:
    "descriptor metadata only; providerTargetStatus is availability authority",
  edgeFamilyStatus:
    "alias of formPackagePublicationStatus; not Form Family maturity",
  formPackageStatus: "alias of formPackagePublicationStatus",
  formFamilyCurrent:
    "retained Edge-family compatibility field; currentFamilyIndex is corpus authority",
  candidateSetDigest:
    "retained Edge-family compatibility digest; currentFamilyIndexDigest is corpus authority",
  openPublicationBlockers:
    "retained beta-history count; specificationReleaseStatus is Specification authority",
});

const ROOT_MARKERS = [
  BLOCKER_LEDGER,
  FAMILY_CANDIDATE_SET,
  CURRENT_FAMILY_INDEX,
  RELEASE_VERSION,
  PROVIDER_RELEASE_IDENTITIES,
  SPECIFICATION_RELEASES,
];

/**
 * findRepositoryRoot walks up from a directory until it finds the tree that
 * carries every file the status is derived from. It returns null rather than
 * guessing, because a copy of website/ alone has nothing to derive from.
 */
export function findRepositoryRoot(startDirectory) {
  let directory = path.resolve(startDirectory);
  for (;;) {
    if (ROOT_MARKERS.every((marker) => existsSync(path.join(directory, marker)))) {
      return directory;
    }
    const parent = path.dirname(directory);
    if (parent === directory) {
      return null;
    }
    directory = parent;
  }
}

function readJson(repositoryRoot, relativePath) {
  const filePath = path.join(repositoryRoot, relativePath);
  try {
    return JSON.parse(readFileSync(filePath, "utf8"));
  } catch (error) {
    throw new Error(`${relativePath}: cannot be read as JSON (${error.message})`);
  }
}

function stableVersionParts(value) {
  if (typeof value !== "string") return null;
  const parts = /^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$/.exec(value);
  return parts?.[0] === value ? parts : null;
}

function validateCurrentProviderRegistryReadback(entry) {
  const version = entry?.version;
  const readback = entry?.registryReadback;
  const expectedPlatforms = [
    "darwin_amd64",
    "darwin_arm64",
    "linux_amd64",
    "linux_arm64",
    "windows_amd64",
  ];
  const valid =
    stableVersionParts(version) !== null &&
    entry?.tag === `v${version}` &&
    entry?.status === "assigned" &&
    typeof entry?.tagObject === "string" &&
    /^[0-9a-f]{40}$/.test(entry.tagObject) &&
    typeof entry?.commit === "string" &&
    /^[0-9a-f]{40}$/.test(entry.commit) &&
    readback?.format === "takoform.provider-registry-readback@v1" &&
    readback?.providerAddress === "registry.terraform.io/tako0614/takoform" &&
    readback?.githubRelease?.immutable === true &&
    readback?.githubRelease?.url ===
      `https://github.com/tako0614/terraform-provider-takoform/releases/tag/v${version}` &&
    readback?.registry?.versionsUrl ===
      "https://registry.terraform.io/v1/providers/tako0614/takoform/versions" &&
    readback?.registry?.downloadUrl ===
      `https://registry.terraform.io/v1/providers/tako0614/takoform/${version}/download/linux/amd64` &&
    readback?.registry?.protocol === "6.0" &&
    JSON.stringify(readback?.registry?.platforms) ===
      JSON.stringify(expectedPlatforms) &&
    /^[0-9a-f]{64}$/.test(readback?.registry?.linuxAmd64Sha256 ?? "") &&
    readback?.installation?.product === "OpenTofu" &&
    readback?.installation?.providerVersion === version &&
    /^[0-9A-F]{16}$/.test(readback?.installation?.signingKeyId ?? "") &&
    /^[0-9a-f]{64}$/.test(readback?.installation?.lockfileSha256 ?? "") &&
    /^[0-9a-f]{64}$/.test(readback?.installation?.schemaSha256 ?? "") &&
    Number.isInteger(readback?.installation?.resourceSchemaCount) &&
    readback.installation.resourceSchemaCount > 0;
  if (!valid) {
    throw new Error(
      `${PROVIDER_RELEASE_IDENTITIES}: Provider ${version} Registry readback is incomplete`,
    );
  }
  return entry;
}

function providerReleaseEntries(repositoryRoot) {
  const ledger = readJson(repositoryRoot, PROVIDER_RELEASE_IDENTITIES);
  const entries = Array.isArray(ledger.entries) ? ledger.entries : [];
  if (new Set(entries.map((entry) => entry?.version)).size !== entries.length) {
    throw new Error(`${PROVIDER_RELEASE_IDENTITIES}: duplicate Provider version`);
  }
  return entries;
}

function latestPublishedV1FromEntries(entries, formIdentityLedger) {
  const v1Rosters = (formIdentityLedger.releases ?? []).filter(
    (release) => release?.portableApiVersion === PROVIDER_V1_API,
  );
  const versions = new Set(v1Rosters.map((release) => release.providerVersion));
  if (versions.size !== v1Rosters.length) {
    throw new Error(`${PROVIDER_FORM_IDENTITIES}: duplicate v1 FormRef roster`);
  }
  const releaseEntry = entries.filter((entry) =>
    entry != null && Object.hasOwn(entry, "registryReadback") && versions.has(entry.version)
  ).at(-1);
  if (!releaseEntry) {
    throw new Error(`${PROVIDER_RELEASE_IDENTITIES}: no Registry-readback v1 Provider roster`);
  }
  validateCurrentProviderRegistryReadback(releaseEntry);
  const formRoster = v1Rosters.find((release) => release.providerVersion === releaseEntry.version);
  if (!Array.isArray(formRoster?.forms) ||
      releaseEntry.registryReadback.installation.resourceSchemaCount !== formRoster.forms.length) {
    throw new Error(
      `${PROVIDER_RELEASE_IDENTITIES}: Provider ${releaseEntry.version} Registry schema count differs from its published v1 FormRef roster`,
    );
  }
  return { version: releaseEntry.version, releaseEntry, formRoster };
}

// The newest Registry version may use URL identities instead of v1 FormRefs.
// This separate readback-backed selection preserves the latest v1 roster for
// compatibility reports without mislabeling it as the latest Provider.
export function deriveLatestPublishedV1Provider(repositoryRoot) {
  return latestPublishedV1FromEntries(
    providerReleaseEntries(repositoryRoot),
    readJson(repositoryRoot, PROVIDER_FORM_IDENTITIES),
  );
}

function publishedV5URLRoster(repositoryRoot, descriptor) {
  const pathToCandidate = `release/candidates/provider-v${descriptor.version}-form-identities.json`;
  const candidate = readJson(repositoryRoot, pathToCandidate);
  const forms = candidate.forms;
  if (candidate.format !== "takoform.provider-candidate-form-urls@v1" ||
      candidate.providerVersion !== descriptor.version ||
      candidate.portableApiVersion !== PROVIDER_V5_API ||
      candidate.formPublisherRepository !== descriptor.formPublisherRepository ||
      candidate.formPublisherCommit !== descriptor.formPublisherCommit ||
      !Array.isArray(forms) || forms.length !== 18 ||
      new Set(forms.map((form) => form?.resourceType)).size !== 18 ||
      new Set(forms.map((form) => form?.formURL)).size !== 18 ||
      forms.some((form) => !/^takoform_[a-z0-9_]+$/u.test(form?.resourceType ?? "") ||
        !/^https:\/\/edge\.forms\.takoform\.com\/forms\/[A-Za-z][A-Za-z0-9]*\/[0-9]+\.[0-9]+\.[0-9]+\/$/u.test(form?.formURL ?? "")) ||
      createHash("sha256").update(JSON.stringify(forms.map((form) => form.formURL).sort())).digest("hex") !==
        PROVIDER_V5_URL_ROSTER_SHA256) {
    throw new Error(`${pathToCandidate}: expected the exact 18-URL Provider ${descriptor.version} candidate contract`);
  }
  return forms;
}

/**
 * deriveSiteStatusFacts reads every release, protocol, family and package fact
 * out of the repository. Nothing here is a literal a human keeps in step by
 * hand, and nothing here depends on when or where the build ran.
 */
export function deriveSiteStatusFacts(repositoryRoot) {
  const releaseVersion = readJson(repositoryRoot, RELEASE_VERSION);
  const providerReleaseTarget = releaseVersion.version;
  if (
    !["4", "5"].includes(stableVersionParts(providerReleaseTarget)?.[1]) ||
    releaseVersion.tag !== `v${providerReleaseTarget}` ||
    releaseVersion.publicationStatus !== "candidate-only"
  ) {
    throw new Error(
      `${RELEASE_VERSION}: expected an exact stable Provider 4 or 5 version, matching tag and candidate-only publicationStatus`,
    );
  }
  // Keep this module self-contained for isolated website copies. The complete
  // release descriptor validator lives in scripts/; this projection checks the
  // target identity and exact candidate mirror before deriving availability.
  const candidateDescriptorPath =
    `release/candidates/provider-v${providerReleaseTarget}.json`;
  if (!readFileSync(path.join(repositoryRoot, RELEASE_VERSION)).equals(
    readFileSync(path.join(repositoryRoot, candidateDescriptorPath)),
  )) {
    throw new Error(`${RELEASE_VERSION}: bytes differ from ${candidateDescriptorPath}`);
  }

  const specificationReleases = readJson(repositoryRoot, SPECIFICATION_RELEASES);
  const specificationVersion = specificationReleases.candidate?.version;
  const hostApiCurrent = specificationReleases.candidate?.hostApiLane;
  if (
    specificationReleases.kind !== "takoform.specification-releases@v1" ||
    specificationVersion !== "1.1" ||
    !Array.isArray(specificationReleases.releases)
  ) {
    throw new Error(
      `${SPECIFICATION_RELEASES}: expected the Specification 1.1 candidate and append-only releases`,
    );
  }
  if (typeof hostApiCurrent !== "string" || hostApiCurrent === "") {
    throw new Error(
      `${SPECIFICATION_RELEASES}: candidate.hostApiLane must be a non-empty string`,
    );
  }
  if (specificationReleases.candidate?.hostApiEffect !== "none") {
    throw new Error(
      `${SPECIFICATION_RELEASES}: Specification 1.1 must not publish or promote the Host API lane`,
    );
  }
  // Retained W09/Provider compatibility metadata. Core API publication is
  // owned by the external Core repository and is intentionally not represented
  // by a new site-status field.
  const hostApiPublicationStatus = "unpublished-candidate";
  const hostApiMaturityMatch = hostApiCurrent.match(/\/v\d+(alpha|beta)\d+$/);
  const hostApiMaturity = hostApiMaturityMatch?.[1] ??
    (/\/v\d+$/.test(hostApiCurrent) ? "stable" : null);
  if (hostApiMaturity === null) {
    throw new Error(
      `${SPECIFICATION_RELEASES}: cannot derive Host API maturity from ${JSON.stringify(hostApiCurrent)}`,
    );
  }
  const specificationReleaseStatus = specificationReleases.releases.some(
    (release) => release?.version === specificationVersion,
  )
    ? "released"
    : "candidate-open";

  const releaseIdentityEntries = providerReleaseEntries(repositoryRoot);
  const publishedEntries = releaseIdentityEntries.filter((entry) =>
    entry != null && Object.hasOwn(entry, "registryReadback")
  );
  const providerPublished = publishedEntries.at(-1)?.version;
  if (typeof providerPublished !== "string" || providerPublished === "") {
    throw new Error(
      `${PROVIDER_RELEASE_IDENTITIES}: no retained Registry-readback release`,
    );
  }
  const providerPublishedEntry = publishedEntries.at(-1);
  validateCurrentProviderRegistryReadback(providerPublishedEntry);
  const providerTargetEntry = publishedEntries.find(
    (entry) => entry?.version === providerReleaseTarget,
  );
  if (providerTargetEntry) validateCurrentProviderRegistryReadback(providerTargetEntry);
  const providerTargetStatus = providerTargetEntry
    ? "registry-published"
    : releaseVersion.publicationStatus;

  const edgeCandidateSetBytes = readFileSync(
    path.join(repositoryRoot, FAMILY_CANDIDATE_SET),
  );
  const edgeCandidateSet = JSON.parse(edgeCandidateSetBytes.toString("utf8"));
  const currentFamilyIndexBytes = readFileSync(
    path.join(repositoryRoot, CURRENT_FAMILY_INDEX),
  );
  const currentFamilyIndexDocument = JSON.parse(
    currentFamilyIndexBytes.toString("utf8"),
  );
  if (
    currentFamilyIndexDocument.format !== "takoform.current-family-index@v1" ||
    !Array.isArray(currentFamilyIndexDocument.families) ||
    currentFamilyIndexDocument.families.length === 0
  ) {
    throw new Error(
      `${CURRENT_FAMILY_INDEX}: expected a non-empty takoform.current-family-index@v1 document`,
    );
  }
  const familyCandidateSets = currentFamilyIndexDocument.families.map((family) => {
    const candidateSetPath = family?.candidateSet;
    if (typeof candidateSetPath !== "string" || candidateSetPath === "") {
      throw new Error(`${CURRENT_FAMILY_INDEX}: family candidateSet must be a path`);
    }
    const bytes = readFileSync(path.join(repositoryRoot, candidateSetPath));
    const digest = createHash("sha256").update(bytes).digest("hex");
    if (family.sha256 !== digest) {
      throw new Error(
        `${CURRENT_FAMILY_INDEX}: ${candidateSetPath} digest differs from the index`,
      );
    }
    const candidateSet = JSON.parse(bytes.toString("utf8"));
    if (
      candidateSet.family !== family.group ||
      !Array.isArray(candidateSet.forms) ||
      candidateSet.forms.length !== family.formCount
    ) {
      throw new Error(
        `${CURRENT_FAMILY_INDEX}: ${candidateSetPath} identity or Form count differs from the index`,
      );
    }
    return candidateSet;
  });
  const exactSharedValue = (field) => {
    const values = new Set(familyCandidateSets.map((family) => family[field]));
    if (values.size !== 1 || typeof [...values][0] !== "string" || [...values][0] === "") {
      throw new Error(`${CURRENT_FAMILY_INDEX}: every family must share one non-empty ${field}`);
    }
    return [...values][0];
  };
  const formPackagePublicationStatus = exactSharedValue("publicationStatus");
  const formFamilyCurrent = edgeCandidateSet.family;
  // There is no family maturity axis to derive. It was read out of the version
  // segment inside the group, and a group carries none (decision 0049): a
  // channel is a property of a generation, and the family has no generations
  // left to attach one to. What survives is per-Form, which is the axis
  // formMaturity already publishes and the only one the repository can still
  // state truthfully.
  const formMaturity = exactSharedValue("formMaturity");
  const formPackageApiCurrent = exactSharedValue("packageApiVersion");
  if (typeof formFamilyCurrent !== "string" || formFamilyCurrent === "") {
    throw new Error(`${FAMILY_CANDIDATE_SET}: family must be a non-empty string`);
  }
  if (typeof formMaturity !== "string" || formMaturity === "") {
    throw new Error(
      `${FAMILY_CANDIDATE_SET}: formMaturity must be a non-empty string`,
    );
  }
  if (formMaturity !== "experimental") {
    throw new Error(
      `${CURRENT_FAMILY_INDEX}: current Form definitions must be experimental`,
    );
  }
  if (
    typeof formPackageApiCurrent !== "string" ||
    formPackageApiCurrent === ""
  ) {
    throw new Error(
      `${FAMILY_CANDIDATE_SET}: packageApiVersion must be a non-empty string`,
    );
  }
  const currentFormCount = familyCandidateSets.reduce(
    (total, family) => total + family.forms.length,
    0,
  );
  // The installed schema is compared against the published Provider's own
  // identity roster (v1 FormRefs or v5 exact URLs), not currentFormCount. That is the retained
  // aggregate corpus this repository still carries; the published Provider
  // registers exactly the Forms its own identity ledger release names, and a
  // Provider that selects a publisher subset is expected to differ from the
  // aggregate. The roster is the only count the Registry readback can falsify.
  const providerFormIdentities = readJson(repositoryRoot, PROVIDER_FORM_IDENTITIES);
  latestPublishedV1FromEntries(releaseIdentityEntries, providerFormIdentities);
  const publishedMajor = stableVersionParts(providerPublished)?.[1];
  if (publishedMajor === "5" && providerPublished !== releaseVersion.version) {
    throw new Error(`${PROVIDER_RELEASE_IDENTITIES}: published Provider ${providerPublished} is not the selected URL candidate`);
  }
  const publishedV1Rosters = (providerFormIdentities.releases ?? []).filter(
    (release) => release?.providerVersion === providerPublished && release?.portableApiVersion === PROVIDER_V1_API,
  );
  const publishedRoster = publishedMajor === "5"
    ? publishedV5URLRoster(repositoryRoot, releaseVersion)
    : publishedV1Rosters.length === 1 ? publishedV1Rosters[0].forms : null;
  if (!Array.isArray(publishedRoster)) {
    throw new Error(`${PROVIDER_FORM_IDENTITIES}: expected one Form roster for the published Provider ${providerPublished}`);
  }
  // Provider 5 registers the 18 exact published Edge Forms 1.0.0 plus the
  // generic `takoform_resource` for arbitrary Takoform v1 Forms (19 total).
  const expectedPublishedSchemaCount = publishedMajor === "5"
    ? publishedRoster.length + 1
    : publishedRoster.length;
  if (
    providerPublishedEntry.registryReadback.installation.resourceSchemaCount !==
      expectedPublishedSchemaCount
  ) {
    throw new Error(
      `${PROVIDER_RELEASE_IDENTITIES}: Provider ${providerPublished} Registry schema count differs from its published ${publishedMajor === "5" ? "URL" : "FormRef"} roster`,
    );
  }

  const ledger = readJson(repositoryRoot, BLOCKER_LEDGER);
  if (!Array.isArray(ledger.blockers)) {
    throw new Error(`${BLOCKER_LEDGER}: blockers must be an array`);
  }
  const openPublicationBlockers = ledger.blockers.filter(
    (blocker) => blocker?.status === "open",
  ).length;

  const facts = {
    format: "takoform.site-status@v4",
    providerPublished,
    providerTarget: providerReleaseTarget,
    providerTargetStatus,
    hostApiCurrent,
    hostApiMaturity,
    formFamilyCurrent,
    formPackageApiCurrent,
    formPackageStatus: formPackagePublicationStatus,
    currentFormCount,
    formMaturity,
    formPackagePublicationStatus,
    candidateSetDigest: `sha256:${createHash("sha256").update(edgeCandidateSetBytes).digest("hex")}`,
    openPublicationBlockers,
    providerCurrent: providerPublished,
    // The release descriptor intentionally remains candidate-only even after
    // the Provider bytes are Registry-published. Keep this legacy field
    // explicit so callers cannot mistake descriptor metadata for availability.
    edgePreviewProvider: `${providerReleaseTarget}-candidate-only`,
    edgeFamilyStatus: formPackagePublicationStatus,
    specificationVersion,
    specificationReleaseStatus,
    currentFamilyIndex: CURRENT_FAMILY_INDEX,
    currentFamilyIndexDigest: `sha256:${createHash("sha256").update(currentFamilyIndexBytes).digest("hex")}`,
    currentFamilyCount: currentFamilyIndexDocument.families.length,
    hostApiPublicationStatus,
  };
  return Object.fromEntries(
    SITE_STATUS_FIELDS.map((field) => [field, facts[field]]),
  );
}

export function renderSiteStatusDocument(facts) {
  const document = Object.fromEntries(
    SITE_STATUS_FIELDS.map((field) => [field, facts[field]]),
  );
  return `${JSON.stringify(document, null, 2)}\n`;
}

function readCommitted(filePath) {
  if (!existsSync(filePath)) {
    return null;
  }
  try {
    return JSON.parse(readFileSync(filePath, "utf8"));
  } catch {
    return null;
  }
}

/**
 * prepareSiteStatus is the build-time entry point. `siteDirectory` is the
 * VitePress source root (the directory holding .vitepress/ and static/).
 *
 * It returns the facts the footer renders, which are exactly the facts the
 * JSON document states.
 */
export function prepareSiteStatus(siteDirectory, { write = true } = {}) {
  if (typeof write !== "boolean") {
    throw new TypeError("prepareSiteStatus write option must be a boolean");
  }

  const statusPath = path.join(siteDirectory, SITE_STATUS_SITE_PATH);
  const repositoryRoot = findRepositoryRoot(siteDirectory);

  if (!write) {
    if (repositoryRoot === null) {
      throw new Error(
        `${SITE_STATUS_SITE_PATH} cannot be prepared read-only because no ` +
          "repository root is reachable from this copy",
      );
    }

    const facts = deriveSiteStatusFacts(repositoryRoot);
    let committedBytes;
    try {
      committedBytes = readFileSync(statusPath);
    } catch (error) {
      throw new Error(
        `${SITE_STATUS_REPOSITORY_PATH} is missing or unreadable in read-only ` +
          `mode (${error.message})`,
      );
    }
    const expectedBytes = Buffer.from(renderSiteStatusDocument(facts), "utf8");
    if (!committedBytes.equals(expectedBytes)) {
      throw new Error(
        `${SITE_STATUS_REPOSITORY_PATH} is stale: committed bytes do not ` +
          "match renderSiteStatusDocument(repository facts) in read-only mode; " +
          "run bun run website:build",
      );
    }
    return facts;
  }

  if (repositoryRoot === null) {
    const committed = readCommitted(statusPath);
    if (committed === null) {
      throw new Error(
        `${SITE_STATUS_SITE_PATH} is missing and no repository root is reachable ` +
          "from this copy; the status document cannot be derived",
      );
    }
    // A frozen copy of website/ alone: the committed document is the only
    // truth available and re-deriving it here would be a fabrication.
    return Object.fromEntries(
      SITE_STATUS_FIELDS.map((field) => [field, committed[field]]),
    );
  }

  const facts = deriveSiteStatusFacts(repositoryRoot);
  mkdirSync(path.dirname(statusPath), { recursive: true });
  writeFileSync(statusPath, renderSiteStatusDocument(facts));
  return facts;
}
