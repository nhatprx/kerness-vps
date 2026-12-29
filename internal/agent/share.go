package agent

// The least that a VPS runs well with. Setup gives it this much on the smallest PC.
const (
	LeastCPU      = 2
	LeastMemoryGB = 4
)

// Share is how much of a PC its VPS may use at most, unless the owner decides otherwise. Windows keeps 4 threads and a
// quarter of its memory, at least 8 GB, unless that leaves too little for the VPS.
func Share(threads, memoryGB int) (cpu, maxMemoryGB int) {
	return max(LeastCPU, threads-4), max(LeastMemoryGB, memoryGB-max(8, memoryGB/4))
}
