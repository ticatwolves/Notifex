// Command terraform-provider-notifex is the Notifex Terraform provider: it
// triggers workflows and reads them; it never configures Notifex (ADR-018 §1).
package main

import (
	"context"
	"flag"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"

	"github.com/ticatwolves/notifex/terraform-provider-notifex/internal/provider"
)

// Address is the provider's registry address. A placeholder until the
// provider is published (the namespace is the owner's call).
const Address = "registry.terraform.io/notifex/notifex"

func main() {
	debug := flag.Bool("debug", false, "run with support for debuggers like delve")
	flag.Parse()
	if err := providerserver.Serve(context.Background(), provider.New(provider.Version), providerserver.ServeOpts{
		Address: Address, Debug: *debug,
	}); err != nil {
		log.Fatal(err)
	}
}
