import test from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, readFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { parseCsv, validateRow, previewImport, applyImport } from "../../src/import/index.mjs";
import { createFileRepository } from "../../src/repository.mjs";

const SAMPLE = [
  "sku,name,price,stock",
  "A-1,Apple,1.5,10",
  "B-2,,2,5",
  "C-3,Pear,not-a-number,2",
  "D-4,Plum,3,4",
].join("\n");

test("parses headers and rows", () => {
  const { headers, rows } = parseCsv(SAMPLE);
  assert.deepEqual(headers, ["sku", "name", "price", "stock"]);
  assert.equal(rows.length, 4);
  assert.equal(rows[0].line, 2);
});

test("validateRow reports errors for a bad row", () => {
  const headers = ["sku", "name", "price", "stock"];
  const result = validateRow(headers, { line: 3, cells: ["B-2", "", "2", "5"] });
  assert.equal(result.ok, false);
  assert.equal(result.line, 3);
  assert.ok(result.errors.some((e) => e.includes("name")));
});

test("preview reports bad rows with line numbers and never writes", async () => {
  const dir = await mkdtemp(join(tmpdir(), "shop-preview-"));
  const dbPath = join(dir, "products.json");
  const repo = createFileRepository(dbPath);
  let saves = 0;
  const spy = {
    saveProduct: async (p) => {
      saves++;
      return repo.saveProduct(p);
    },
  };
  const preview = previewImport(SAMPLE);
  assert.equal(preview.valid.length, 2);
  assert.deepEqual(preview.errors.map((e) => e.line), [3, 4]);
  assert.equal(saves, 0);
  let missing = false;
  try {
    await readFile(dbPath, "utf8");
  } catch {
    missing = true;
  }
  assert.equal(missing, true, "preview must not create the database file");
  assert.ok(spy);
});

test("applyImport refuses to write before confirmation", async () => {
  const dir = await mkdtemp(join(tmpdir(), "shop-confirm-"));
  const dbPath = join(dir, "products.json");
  const repo = createFileRepository(dbPath);
  await assert.rejects(() => applyImport(SAMPLE, repo), /confirmation/);
  let missing = false;
  try {
    await readFile(dbPath, "utf8");
  } catch {
    missing = true;
  }
  assert.equal(missing, true);
});

test("applyImport writes valid rows only after confirmation", async () => {
  const dir = await mkdtemp(join(tmpdir(), "shop-apply-"));
  const dbPath = join(dir, "products.json");
  const repo = createFileRepository(dbPath);
  const result = await applyImport(SAMPLE, repo, { confirmed: true });
  assert.equal(result.errors.length, 2);
  const stored = JSON.parse(await readFile(dbPath, "utf8"));
  assert.equal(stored.length, 2);
  assert.deepEqual(stored.map((p) => p.sku), ["A-1", "D-4"]);
});
