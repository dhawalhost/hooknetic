package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/dhawalhost/hookento/internal/license"
)

const licenseUsage = `hookento license keys                              make a signing key pair (do this once)
hookento license issue -customer "Acme" -days 365   make a customer's licence key
                                                    (reads HOOKENTO_LICENSE_PRIVATE_KEY)`

// licenses is run by the vendor, never on a customer's server.
func licenses(args []string) error {
	if len(args) < 1 {
		return errors.New("usage:\n" + licenseUsage)
	}
	switch args[0] {
	case "keys":
		pub, priv, err := license.NewKeys()
		if err != nil {
			return err
		}
		fmt.Printf("Public key, for building the copies you give out:\n%s\n\nPrivate key. Keep it secret and backed up: whoever has it can make licences.\n%s\n", pub, priv)
		return nil
	case "issue":
		f := flag.NewFlagSet("issue", flag.ExitOnError)
		customer := f.String("customer", "", "who the licence is for")
		days := f.Int("days", 365, "how long it lasts")
		if err := f.Parse(args[1:]); err != nil {
			return err
		}
		if *customer == "" || *days < 1 {
			return errors.New("set -customer and a positive -days")
		}
		key, err := license.Issue(os.Getenv("HOOKENTO_LICENSE_PRIVATE_KEY"), *customer, time.Now().AddDate(0, 0, *days))
		if err != nil {
			return err
		}
		fmt.Println(key)
		return nil
	}
	return errors.New("usage:\n" + licenseUsage)
}
