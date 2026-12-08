// Command api is the platform API: packages, recovery requests and lab jobs.
// Nothing is implemented yet (block D2 in docs/plan.md).
package main

import "fmt"

// serviceName identifies this service in logs and messages.
func serviceName() string {
	return "api"
}

func main() {
	fmt.Printf("%s: not implemented\n", serviceName())
}
