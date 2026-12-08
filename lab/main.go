// Command lab is the simulated lab: it pulls jobs from the platform, asks the
// operator for approval and keeps the vault. It always calls the platform; the
// platform never calls it. Nothing is implemented yet (block D3 in docs/plan.md).
package main

import "fmt"

// serviceName identifies this service in logs and messages.
func serviceName() string {
	return "lab"
}

func main() {
	fmt.Printf("%s: not implemented\n", serviceName())
}
