package cmd

import "github.com/MamunAlshawa/PodmeCli/internal/store"

// parseEnvFlags merges an optional env file with repeatable --env overrides.
// File values are loaded first so an explicit --env wins.
func parseEnvFlags(specs []string, file string) (map[string]string, error) {
	var out map[string]string
	if file != "" {
		values, err := store.ParseEnvFile(file)
		if err != nil {
			return nil, err
		}
		out = values
	}
	if len(specs) > 0 {
		values, err := store.ParseEnvArgs(specs)
		if err != nil {
			return nil, err
		}
		if out == nil {
			out = map[string]string{}
		}
		for key, value := range values {
			out[key] = value
		}
	}
	return out, nil
}
