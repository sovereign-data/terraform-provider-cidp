// Command terraform-provider-cidp is the Terraform provider for the
// CIDP data service v1 API.
package main

import (
	"context"
	"flag"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"

	"github.com/sovereign-data/terraform-provider-cidp/internal/provider"
)

//go:generate go tool tfplugindocs generate --provider-name cidp

// version is set by goreleaser.
var version = "dev"

func main() {
	var debug bool
	flag.BoolVar(&debug, "debug", false, "run with support for debuggers like delve")
	flag.Parse()

	err := providerserver.Serve(context.Background(), provider.New(version), providerserver.ServeOpts{
		Address: "registry.terraform.io/sovereign-data/cidp",
		Debug:   debug,
	})
	if err != nil {
		log.Fatal(err.Error())
	}
}
