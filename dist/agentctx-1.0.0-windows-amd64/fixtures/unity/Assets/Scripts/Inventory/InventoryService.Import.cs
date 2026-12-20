using System;
using System.Collections.Generic;

namespace Shop.Inventory
{
    public partial class InventoryService
    {
        public IReadOnlyList<Item> PreviewImport(string csv)
        {
            var preview = new List<Item>();
            foreach (var line in csv.Split('\n'))
            {
                if (string.IsNullOrWhiteSpace(line)) continue;
                var row = ValidateRow(line);
                if (row != null) preview.Add(row);
            }
            return preview;
        }

        public Item ValidateRow(string line)
        {
            var parts = line.Split(',');
            if (parts.Length < 3) return null;
            if (!decimal.TryParse(parts[2], out var price) || price < 0) return null;
            return new Item { Sku = parts[0].Trim(), Name = parts[1].Trim(), Price = price, Quantity = 0 };
        }
    }
}
