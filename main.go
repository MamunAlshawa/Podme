package main

import (
	"fmt"
	"os"

	"github.com/MamunAlshawa/PodmeCli/cmd"
	"github.com/MamunAlshawa/PodmeCli/internal/store"
)

func main() {
	if err := cmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, store.RedactSensitive(err.Error()))
		os.Exit(1)
	}
}
