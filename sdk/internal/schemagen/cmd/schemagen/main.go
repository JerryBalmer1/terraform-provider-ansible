// Command schemagen writes the sdk JSON Schema files. Run it from the sdk
// module: go generate ./ (or go run ./internal/schemagen/cmd/schemagen -out ../schema).
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/internal/schemagen"
)

func main() {
	out := flag.String("out", "../schema", "directory to write the schema files to")
	flag.Parse()
	files, err := schemagen.Files()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		p := filepath.Join(*out, n)
		if err := os.WriteFile(p, files[n], 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("wrote", p)
	}
}
