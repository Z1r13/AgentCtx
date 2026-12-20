using System;
using System.Collections.Generic;

namespace Shop.Inventory
{
    public partial class InventoryService
    {
        private readonly List<Item> _items = new();

        public void AddItem(string sku)
        {
            AddItem(sku, 1);
        }

        public void AddItem(string sku, int quantity)
        {
            if (string.IsNullOrWhiteSpace(sku)) throw new ArgumentException("sku");
            _items.Add(new Item { Sku = sku, Quantity = quantity });
        }

        public int Count => _items.Count;
    }
}
