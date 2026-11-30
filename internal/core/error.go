package core

import (
	"errors"
	"fmt"
	"net/http"
)

// ErrNotFound is an expected result. The server answers 404 without calling OnError.
var ErrNotFound = errors.New("tifa: not found")

// ErrSSRBusy means the render queue is full or its wait budget expired.
var ErrSSRBusy = errors.New("tifa: render queue busy")

// ClientError is a mistake of the client that a function here found, such as a body that does
// not decode: its status and a message safe to show. It never reaches an app. Every function of
// tifa and server that calls one that may return it passes the error through Public, which turns
// it into a tifa.Error.
type ClientError struct {
	Status  int
	Message string
}

func (e ClientError) Error() string { return fmt.Sprintf("%d %s", e.Status, e.Message) }

// Public returns err as an E, the tifa.Error of the public package, when it is a ClientError, and
// err as it is otherwise. E has the fields of ClientError, so the conversion is a copy of two
// fields, and a change to either type that breaks it fails to compile.
func Public[E interface {
	~struct {
		Status  int
		Message string
	}
	error
}](err error) error {
	if e, ok := err.(ClientError); ok {
		return E(e)
	}
	return err
}

func clientError(status int, message string) ClientError {
	if message == "" {
		message = http.StatusText(status)
	}
	return ClientError{Status: status, Message: message}
}
