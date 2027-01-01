package main

import (
	_ "embed"
	"errors"
	"io"
)

//go:embed completion.bash
var bashCompletion string

func completion(out io.Writer, args []string) error {
	if len(args) != 1 || args[0] != "bash" {
		return errors.New("usage: mcmctl completion bash")
	}
	_, err := io.WriteString(out, bashCompletion)
	return err
}
