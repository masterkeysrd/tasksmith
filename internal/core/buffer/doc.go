// Package buffer provides lightweight, allocation-conscious byte buffers.
//
// [Ring] is a bounded rolling byte buffer that retains the most recent N bytes
// written to it. It grows lazily for small inputs and switches to an in-place
// circular buffer once the cap is reached so steady-state writes perform zero
// heap allocations.
package buffer
