//go:build race

package tui

// orderStride walks one interleaving in eight under the race detector, which runs the
// walk past CI's ten minutes: CI's race run looks for data races in each script, and
// every push walks every interleaving without it (make quick).
const orderStride = 8
