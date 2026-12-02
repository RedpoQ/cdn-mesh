//go:build router_only

package main

import "errors"

const usage = "usage: cdn-mesh <preflight|router|profile|version>"

func runOther([]string) error { return errors.New(usage) }
