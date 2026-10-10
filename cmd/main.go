package main

import (
	"fmt"
	"host-hive/cmd/command"
	"os"
)

func main() {
	if err := command.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
