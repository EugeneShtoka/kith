//go:build race

package proxy

// everyPair is false under the race detector, which runs every pair past go test's ten
// minutes: CI's race run takes each event once first and once second, and every push
// runs every pair without it (make quick).
const everyPair = false
