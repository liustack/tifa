package core

import "reflect"

// use is Use keyed by the code pointer of load, as tifa.Use keys the function of the app.
func use[T any](c *Ctx, load func(*Ctx) (T, error)) (T, error) {
	return Use(c, reflect.ValueOf(load).Pointer(), load)
}

// loadInput is LoadInput keyed by load and with the Validate methods server.LoadInput runs,
// with this package's Ctx in place of tifa.Ctx.
func loadInput[T, Q any](load func(*Ctx, Q) (T, error)) func(*Ctx) (any, error) {
	return LoadInput(reflect.ValueOf(load).Pointer(), load, func(c *Ctx, v any) error {
		switch v := v.(type) {
		case interface{ Validate(*Ctx) error }:
			return v.Validate(c)
		case interface{ Validate() error }:
			return v.Validate()
		}
		return nil
	})
}
