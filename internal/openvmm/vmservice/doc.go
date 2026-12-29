// Package vmservice is the Go ttrpc client for OpenVMM's VM service
// (openvmm_ttrpc_vmservice), generated from vmservice.proto.
//
// vmservice.proto is copied from github.com/microsoft/openvmm (MIT license)
// at commit ea38b80128a452a59406815d2c9ae8f880e263b8, the revision the
// Linux-host port pins, plus the DevicesConfig.scsi_controllers field
// (SCSIControllerConfig) from the port's proposed OpenVMM change
// (hack/linux-port/openvmm-patches). To regenerate, with protoc v26.0,
// protoc-gen-go v1.36.12 and protoc-gen-go-ttrpc v1.2.8:
//
//	protoc -I . --go_out=. --go_opt=paths=source_relative \
//	  --go_opt=Mvmservice.proto=github.com/Microsoft/hcsshim/internal/openvmm/vmservice \
//	  --go-ttrpc_out=. --go-ttrpc_opt=paths=source_relative \
//	  --go-ttrpc_opt=Mvmservice.proto=github.com/Microsoft/hcsshim/internal/openvmm/vmservice \
//	  vmservice.proto
package vmservice
