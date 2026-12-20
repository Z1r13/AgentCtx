import { mkdir, readFile, writeFile } from "node:fs/promises";
import { dirname } from "node:path";

// File-backed product repository. It writes only when saveProduct is called.
export function createFileRepository(filePath) {
  return {
    async saveProduct(product) {
      let items = [];
      try {
        items = JSON.parse(await readFile(filePath, "utf8"));
      } catch {
        items = [];
      }
      items.push(product);
      await mkdir(dirname(filePath), { recursive: true });
      await writeFile(filePath, JSON.stringify(items, null, 2), "utf8");
    },
    async all() {
      try {
        return JSON.parse(await readFile(filePath, "utf8"));
      } catch {
        return [];
      }
    },
  };
}
