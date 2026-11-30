package tifa_test

import (
	"testing"

	"github.com/liustack/tifa"
)

func TestFieldsErr(t *testing.T) {
	if err := (tifa.Fields{}).Err(); err != nil {
		t.Fatalf("empty Fields: Err() = %v, want nil", err)
	}
	var none tifa.Fields
	if err := none.Err(); err != nil {
		t.Fatalf("nil Fields: Err() = %v, want nil", err)
	}
	f := tifa.Fields{"carrier": "pick one"}
	err := f.Err()
	got, ok := err.(tifa.Fields)
	if !ok || got["carrier"] != "pick one" {
		t.Fatalf("Err() = %#v, want the Fields itself", err)
	}
}
