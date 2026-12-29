//go:build !windows

package layers

// LCOWScratchFile is the name of an LCOW container's scratch disk in its
// scratch layer folder. On Linux hosts it is a fixed VHD (an ext4 image with
// a VHD footer, like layer.vhd): OpenVMM chooses the disk format by file
// extension and would parse a ".vhdx" file as VHDX.
const LCOWScratchFile = "sandbox.vhd"
