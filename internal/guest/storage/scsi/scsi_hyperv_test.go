//go:build linux && !virtioguest
// +build linux,!virtioguest

package scsi

// Tests for the Hyper-V (VMBus/sysfs) device lookup in scsi_hyperv.go.

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func Test_GetDevicePath_Device_With_Partition(t *testing.T) {
	clearTestDependencies()

	deviceName := "sdd"
	partition := uint64(1)
	deviceWithPartitionName := deviceName + fmt.Sprintf("%d", partition)
	expectedDevicePath := filepath.Join("/dev", deviceWithPartitionName)

	osReadDir = func(_ string) ([]os.DirEntry, error) {
		entry := &fakeDirEntry{name: deviceName}
		return []os.DirEntry{entry}, nil
	}

	osStat = func(_ string) (os.FileInfo, error) {
		return &fakeFileInfo{
			name: deviceWithPartitionName,
		}, nil
	}

	osOpen = osOpenNoop

	getDevicePath = GetDevicePath

	actualPath, err := getDevicePath(context.Background(), 0, 0, partition)
	if err != nil {
		t.Fatalf("expected to get no error, instead got %v", err)
	}
	if actualPath != expectedDevicePath {
		t.Fatalf("expected to get %v, instead got %v", expectedDevicePath, actualPath)
	}
}

func Test_GetDevicePath_Device_With_Partition_Error(t *testing.T) {
	clearTestDependencies()

	deviceName := "sdd"
	partition := uint64(1)

	osReadDir = func(_ string) ([]os.DirEntry, error) {
		entry := &fakeDirEntry{name: deviceName}
		return []os.DirEntry{entry}, nil
	}

	osStat = func(_ string) (os.FileInfo, error) {
		return nil, nil
	}

	osOpen = osOpenNoop

	getDevicePath = GetDevicePath

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	actualPath, err := getDevicePath(ctx, 0, 0, partition)
	if err == nil {
		t.Fatalf("expected to get an error, instead got %v", actualPath)
	}
}

func Test_GetDevicePath_Device_No_Partition_Retries_Stat(t *testing.T) {
	clearTestDependencies()

	deviceName := "sdd"
	expectedDevicePath := filepath.Join("/dev", deviceName)

	osReadDir = func(_ string) ([]os.DirEntry, error) {
		entry := &fakeDirEntry{name: deviceName}
		return []os.DirEntry{entry}, nil
	}

	callNum := 0
	osStat = func(name string) (os.FileInfo, error) {
		if callNum == 0 {
			callNum += 1
			return nil, fs.ErrNotExist
		}
		if callNum == 1 {
			callNum += 1
			return nil, unix.ENXIO
		}
		return nil, nil
	}

	osOpen = osOpenNoop

	getDevicePath = GetDevicePath

	actualPath, err := getDevicePath(context.Background(), 0, 0, 0)
	if err != nil {
		t.Fatalf("expected to get no error, instead got %v", err)
	}
	if actualPath != expectedDevicePath {
		t.Fatalf("expected to get %v, instead got %v", expectedDevicePath, actualPath)
	}
}

func Test_GetDevicePath_Device_No_Partition_Retries_Open(t *testing.T) {
	clearTestDependencies()

	deviceName := "sdd"
	expectedDevicePath := filepath.Join("/dev", deviceName)

	osReadDir = func(_ string) ([]os.DirEntry, error) {
		entry := &fakeDirEntry{name: deviceName}
		return []os.DirEntry{entry}, nil
	}

	osStat = func(_ string) (os.FileInfo, error) {
		return nil, nil
	}

	callNum := 0
	osOpen = func(name string) (*os.File, error) {
		if callNum == 0 {
			callNum += 1
			return nil, fs.ErrNotExist
		}
		if callNum == 1 {
			callNum += 1
			return nil, unix.ENXIO
		}
		return &os.File{}, nil
	}

	getDevicePath = GetDevicePath

	actualPath, err := getDevicePath(context.Background(), 0, 0, 0)
	if err != nil {
		t.Fatalf("expected to get no error, instead got %v", err)
	}
	if actualPath != expectedDevicePath {
		t.Fatalf("expected to get %v, instead got %v", expectedDevicePath, actualPath)
	}
}

func Test_GetDevicePath_Device_No_Partition_Error(t *testing.T) {
	clearTestDependencies()

	osReadDir = func(_ string) ([]os.DirEntry, error) {
		return nil, nil
	}

	osStat = func(name string) (os.FileInfo, error) {
		return nil, fmt.Errorf("should not make this call: %v", name)
	}

	osOpen = osOpenNoop

	getDevicePath = GetDevicePath

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	actualPath, err := getDevicePath(ctx, 0, 0, 0)
	if err == nil {
		t.Fatalf("expected to get an error, instead got %v", actualPath)
	}
}
