package main

import (
	"fmt"
	"os"

	"github.com/MamunAlshawa/PodmeCli/cmd"
)

func main() {
	if err := cmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
