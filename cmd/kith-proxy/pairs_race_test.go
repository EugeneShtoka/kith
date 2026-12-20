//go:build race

package main

// everyPair is false under the race detector, which with every pair's world holding
// !c's deep history runs out of memory and past go test's ten minutes: CI's race run
// takes each event once first and once second, and every push runs every pair
// without it (make quick).
const everyPair = false
