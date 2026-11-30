#!/usr/bin/env bun

import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { readCurrentProviderRelease } from "./provider-release-descriptor.mjs";

const CANDIDATE_FORMAT = "takoform.provider-candidate-form-urls@v1";
const URL_PREFIX = "https://edge.forms.takoform.com/forms/";
// SHA-256 of JSON.stringify(sorted eighteen URL strings) selected from
// takoform-forms 226518b42f6413e7c42dc291c2c9c147b6f96017
// spec/forms.freeze.json. This is independent of the Provider source parser.
const PUBLISHED_URL_ROSTER_SHA256 = "8ba7d6fa0c4e6364a40cdb3d41619f65bde3b23a0b88fa0426c2b2c0e49fcff9";

function fail(message) { throw new Error(`Provider 5 candidate: ${message}`); }
function read(root, path) { return readFileSync(join(root, path), "utf8"); }

// Compare the release projection with the actual registered HCL resource list
// and the exact URL constants in source. Neither list is re-authored here.
export function deriveProvider5Candidate(root) {
  const { descriptor } = readCurrentProviderRelease(root);
  if (descriptor.schemaVersion !== 2) fail("current descriptor is not Provider 5");
  const source = read(root, "internal/edgev2/spec.go");
  const schema = read(root, "internal/provider/v2_schema.go");
  const urls = new Map([...source.matchAll(/^\s*([A-Za-z][A-Za-z0-9]+URL)\s*=\s*"(https:\/\/edge\.forms\.takoform\.com\/forms\/[A-Za-z][A-Za-z0-9]*\/[0-9]+\.[0-9]+\.[0-9]+\/)"/gmu)]
    .map((match) => [match[1], match[2]]));
  const forms = [...schema.matchAll(/^\s*\{"(takoform_[a-z0-9_]+)", edgev2\.([A-Za-z][A-Za-z0-9]+URL),/gmu)]
    .map((match) => ({ resourceType: match[1], formURL: urls.get(match[2]) }));
  if (urls.size !== 18 || forms.length !== 18 ||
      new Set(forms.map((form) => form.resourceType)).size !== 18 ||
      new Set(forms.map((form) => form.formURL)).size !== 18 ||
      forms.some((form) => !form.formURL?.startsWith(URL_PREFIX)) ||
      forms.some((form) => !/^https:\/\/edge\.forms\.takoform\.com\/forms\/([A-Za-z][A-Za-z0-9]*)\/[0-9]+\.[0-9]+\.[0-9]+\/$/u.test(form.formURL))) {
    fail("registered source does not map exactly eighteen unique published Edge URLs");
  }
  const sourceURLs = [...urls.values()].sort();
  if (createHash("sha256").update(JSON.stringify(sourceURLs)).digest("hex") !== PUBLISHED_URL_ROSTER_SHA256) {
    fail("source URL roster differs from the pinned publisher object");
  }
  if (JSON.stringify(forms.map((form) => form.formURL).sort()) !== JSON.stringify(sourceURLs)) {
    fail("registered v2 resources do not cover the exact source URL roster");
  }
  return {
    format: CANDIDATE_FORMAT,
    providerVersion: descriptor.version,
    portableApiVersion: descriptor.versioning.portableApiVersion,
    formPublisherRepository: descriptor.formPublisherRepository,
    formPublisherCommit: descriptor.formPublisherCommit,
    forms: forms.sort((a, b) => a.resourceType.localeCompare(b.resourceType)),
  };
}

export function validateProvider5Candidate(root) {
  const current = readCurrentProviderRelease(root);
  const expected = deriveProvider5Candidate(root);
  let actual;
  try { actual = JSON.parse(read(root, current.candidateFormIdentitiesPath)); }
  catch (error) { fail(`${current.candidateFormIdentitiesPath} is not readable JSON (${error.message})`); }
  if (JSON.stringify(actual) !== JSON.stringify(expected)) {
    fail(`${current.candidateFormIdentitiesPath} is stale or mismatches the registered v2 source`);
  }
  return actual;
}

if (import.meta.main) {
  const root = resolve(import.meta.dirname, "..");
  if (process.argv[2] !== "--check") fail("usage: bun scripts/provider5-candidate.mjs --check");
  const candidate = validateProvider5Candidate(root);
  process.stdout.write(`Provider 5 candidate: ${candidate.forms.length} exact published URLs; no publication claimed\n`);
}
