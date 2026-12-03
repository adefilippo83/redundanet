package main

import (
	"os"
	"testing"
)

// The commands read the default of --network from the data directory of
// whoever runs them. The tests are run by people whose own device has
// joined a network: they are given an empty directory, so that no test
// depends on which one.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "redundanet-test-data")
	if err != nil {
		panic(err)
	}
	_ = os.Setenv("REDUNDANET_DATA_DIR", dir)
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
