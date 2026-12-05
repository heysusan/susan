// Package wiring holds the adapters between the two bounded contexts that the composition root of nexus-dashboard joins: the
// operator, which runs workloads, and projects, which follows items and their requests. Neither context imports the other, so
// these adapters live here, outside internal/, where the dependency rule does not reach.
package wiring
