// Command terraform-provider-takoform-v1 serves the Takoform v1 Host API
// provider plugin.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"

	"github.com/tako0614/terraform-provider-takoform/internal/provider"
)

// version is overridden at build time with -ldflags "-X main.version=<v>".
var version = "dev"

func main() {
	var debug bool
	var showVersion bool
	flag.BoolVar(&debug, "debug", false, "run the provider with support for debuggers like delve")
	flag.BoolVar(&showVersion, "version", false, "print the embedded provider version and exit")
	flag.Parse()
	if showVersion {
		fmt.Println(version)
		return
	}

	opts := providerserver.ServeOpts{
		Address: "registry.terraform.io/tako0614/takoform",
		Debug:   debug,
	}
	if err := providerserver.Serve(context.Background(), provider.NewV1(version), opts); err != nil {
		log.Fatal(err.Error())
	}
}
