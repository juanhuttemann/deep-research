package agent

import "github.com/juanhuttemann/deep-research/internal/tools"

// SafeEndpoint is raw without the parts that can carry a credential (see
// tools.SafeEndpoint, which the search and page clients share).
func SafeEndpoint(raw string) string { return tools.SafeEndpoint(raw) }

// endpointError redacts endpoint wherever err's text names it.
func endpointError(endpoint string, err error) error { return tools.EndpointError(endpoint, err) }
