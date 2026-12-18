package cart

import (
	"example.com/libstest/app/seed"
	"github.com/liustack/tifa"
)

type Line struct {
	SKU   string `json:"sku"`
	Name  string `json:"name"`
	Cents int    `json:"cents"`
	Qty   int    `json:"qty"`
}

type Data struct {
	Lines []Line `json:"lines"`
}

// Load returns a cart of 12 lines.
func Load(c *tifa.Ctx) (Data, error) {
	m := seed.New(29)
	d := Data{}
	for i := 0; i < 12; i++ {
		d.Lines = append(d.Lines, Line{SKU: m.Words(1), Name: m.Words(3), Cents: 199 + m.Int(9800), Qty: 1 + m.Int(4)})
	}
	return d, nil
}
