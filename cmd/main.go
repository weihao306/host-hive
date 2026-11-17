package main

import (
	"fmt"
	"os"

	"host-hive/cmd/command"
)

func main() {
	if err := command.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
