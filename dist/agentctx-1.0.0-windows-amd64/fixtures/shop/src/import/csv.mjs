// CSV product import with preview. Preview must never write to the database.
// Only applyImport(..., { confirmed: true }) may persist products.

export function parseCsv(text) {
  const lines = String(text ?? "").replace(/\r\n/g, "\n").split("\n");
  const nonEmpty = lines.filter((line) => line.trim() !== "");
  if (nonEmpty.length === 0) {
    return { headers: [], rows: [] };
  }
  const headers = splitLine(nonEmpty[0]);
  const rows = [];
  for (let i = 1; i < nonEmpty.length; i++) {
    const cells = splitLine(nonEmpty[i]);
    rows.push({ line: i + 1, cells });
  }
  return { headers, rows };
}

function splitLine(line) {
  return line.split(",").map((cell) => cell.trim());
}

export function validateRow(headers, row) {
  const errors = [];
  const record = {};
  for (let i = 0; i < headers.length; i++) {
    record[headers[i]] = row.cells[i] ?? "";
  }
  if (!record.sku) errors.push("sku is required");
  if (!record.name) errors.push("name is required");
  const price = Number(record.price);
  if (!Number.isFinite(price) || price < 0) errors.push("price must be a non-negative number");
  const stock = Number(record.stock ?? "0");
  if (!Number.isInteger(stock) || stock < 0) errors.push("stock must be a non-negative integer");
  if (errors.length > 0) {
    return { ok: false, line: row.line, errors, record };
  }
  return { ok: true, line: row.line, record: { sku: record.sku, name: record.name, price, stock } };
}

export function previewImport(csvText) {
  const { headers, rows } = parseCsv(csvText);
  const required = ["sku", "name", "price"];
  const missingHeaders = required.filter((h) => !headers.includes(h));
  const errors = [];
  const valid = [];
  if (missingHeaders.length > 0) {
    return { headers, valid, errors: [{ line: 1, errors: ["missing headers: " + missingHeaders.join(", ")] }], missingHeaders };
  }
  for (const row of rows) {
    const result = validateRow(headers, row);
    if (result.ok) valid.push(result.record);
    else errors.push({ line: result.line, errors: result.errors });
  }
  return { headers, valid, errors, missingHeaders };
}

export async function applyImport(csvText, repository, options = {}) {
  if (options.confirmed !== true) {
    throw new Error("import requires explicit confirmation");
  }
  const preview = previewImport(csvText);
  for (const product of preview.valid) {
    await repository.saveProduct(product);
  }
  return { imported: preview.valid.length, errors: preview.errors };
}
