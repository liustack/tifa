// Package apitest is the root of an application with interface routes only, built and run by
// test/e2e: its options.
package apitest

import "github.com/liustack/tifa"

// Greeting is the word the command hello starts with.
var Greeting = tifa.String("hello.greeting", "hello", "The word the command hello starts with")
