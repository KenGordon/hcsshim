package jobobject

// GroupAffinity specifies a processor group and an affinity mask within that group.
// It corresponds to the Win32 GROUP_AFFINITY structure and is used for multi-group
// CPU affinity on machines with more than 64 logical processors (WS2022+).
//
// It is defined for all platforms because it is part of the cow.Container
// interface, which Linux hosts also implement.
type GroupAffinity struct {
	// Mask is the bitmask of processors within Group.
	Mask uint64
	// Group is the processor group number (0-based).
	Group uint16
}
