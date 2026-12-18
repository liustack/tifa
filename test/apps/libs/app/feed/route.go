package feed

import (
	"fmt"

	"example.com/libstest/app/seed"
	"github.com/liustack/tifa"
)

type Event struct {
	ID    int    `json:"id"`
	Who   string `json:"who"`
	What  string `json:"what"`
	Order string `json:"order"`
}

type Data struct {
	Events []Event `json:"events"`
}

var verbs = []string{"paid", "shipped", "refunded", "commented on", "cancelled"}

// Load returns the 400 latest events of a shop's activity feed.
func Load(c *tifa.Ctx) (Data, error) {
	m := seed.New(71)
	d := Data{}
	for i := 0; i < 400; i++ {
		d.Events = append(d.Events, Event{ID: 9000 - i, Who: m.Words(1), What: seed.Pick(m, verbs), Order: fmt.Sprintf("#%d", 5000+m.Int(4000))})
	}
	return d, nil
}
