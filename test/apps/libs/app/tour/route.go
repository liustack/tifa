package tour

import (
	"example.com/libstest/app/seed"
	"github.com/liustack/tifa"
)

type Step struct {
	Title string `json:"title"`
	Text  string `json:"text"`
}

type Data struct {
	Steps []Step `json:"steps"`
}

// Load returns the 6 steps of a product tour.
func Load(c *tifa.Ctx) (Data, error) {
	m := seed.New(41)
	d := Data{}
	for i := 0; i < 6; i++ {
		d.Steps = append(d.Steps, Step{Title: m.Words(2), Text: m.Words(12)})
	}
	return d, nil
}
