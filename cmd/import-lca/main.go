// Command import-lca loads H-1B filing counts and pay per employer from the
// Department of Labor's LCA disclosure files, so job pages can show an
// employer's sponsorship history and what it paid for similar titles.
//
//	go run ./cmd/import-lca -year FY2025 LCA_Disclosure_Data_FY2025_Q1.xlsx LCA_Disclosure_Data_FY2025_Q2.xlsx ...
//
// Pass every quarter of one fiscal year in one run: each run replaces the
// counts of the employers it finds.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/dsaxena-py/hunt_hq_backend/internal/config"
	"github.com/dsaxena-py/hunt_hq_backend/internal/database"
	"github.com/dsaxena-py/hunt_hq_backend/internal/visa"
)

func main() {
	year := flag.String("year", "", "fiscal year the files cover, e.g. FY2025 (shown to users)")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: import-lca -year FY2025 FILE.xlsx [FILE.xlsx ...]")
		flag.PrintDefaults()
	}
	flag.Parse()
	if *year == "" || flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	db, err := database.Connect(cfg.DB, false)
	if err != nil {
		log.Fatalf("database: %v", err)
	}
	defer database.Close(db)
	if err := database.Migrate(db); err != nil {
		log.Fatalf("migrate: %v", err)
	}
	counts, seen := visa.Counts{}, map[string]bool{}
	for _, path := range flag.Args() {
		n, err := counts.ReadFile(path, seen)
		if err != nil {
			log.Fatalf("%s: %v", path, err)
		}
		log.Printf("%s: %d certified H-1B filings", path, n)
	}
	n, err := counts.Save(context.Background(), db, *year)
	if err != nil {
		log.Fatalf("save: %v", err)
	}
	log.Printf("saved %d employers for %s", n, *year)
}
