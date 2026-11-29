package rootcycle

import (
	"github.com/liustack/tifa"

	"example.com/rootcycle/app/products"
)

var Names = products.Names

var Limit = tifa.Int("limit", 10, "How many names to show")
