import Darwin
import Foundation
import Virtualization

/// hcsshim's Hyper-V socket service GUID for a vsock port (gcs.VsockServiceID),
/// which OpenVMM appends to its hybrid-vsock prefix.
func vsockServiceID(_ port: UInt32) -> String {
    String(format: "%08x-facb-11e6-bd58-64006a7986d3", port)
}

/// Relays guest connections to host vsock ports to Unix sockets named the way
/// OpenVMM names them (<prefix>_<service GUID>), so a host listener written for
/// OpenVMM works unchanged. Each connection is relayed independently; a port
/// with no listening socket refuses the connection, as on OpenVMM.
final class VsockRelay: NSObject, VZVirtioSocketListenerDelegate {
    let listener = VZVirtioSocketListener()
    private let prefix: String
    private let lock = NSLock()
    private var live: [ObjectIdentifier: (VZVirtioSocketConnection, Int32)] = [:]
    private var stopping = false

    init(prefix: String) {
        self.prefix = prefix
        super.init()
        listener.delegate = self
    }

    func listener(
        _ listener: VZVirtioSocketListener,
        shouldAcceptNewConnection connection: VZVirtioSocketConnection,
        from socketDevice: VZVirtioSocketDevice
    ) -> Bool {
        let path = prefix + "_" + vsockServiceID(connection.destinationPort)
        guard let host = connectUnix(path) else { return false }
        let guest = connection.fileDescriptor
        let flags = fcntl(guest, F_GETFL)
        if flags >= 0 { _ = fcntl(guest, F_SETFL, flags & ~O_NONBLOCK) }
        let key = ObjectIdentifier(connection)
        lock.lock()
        if stopping {
            lock.unlock()
            Darwin.close(host)
            return false
        }
        live[key] = (connection, host)
        lock.unlock()

        let group = DispatchGroup()
        for (src, dst) in [(guest, host), (host, guest)] {
            group.enter()
            Thread.detachNewThread {
                pump(from: src, to: dst)
                group.leave()
            }
        }
        group.notify(queue: .global()) { [self] in
            lock.lock()
            let entry = live.removeValue(forKey: key)
            lock.unlock()
            if let (conn, fd) = entry {
                Darwin.close(fd)
                conn.close()
            }
        }
        return true
    }

    /// Closes every relayed connection.
    func stop() {
        lock.lock()
        stopping = true
        let all = Array(live.values)
        lock.unlock()
        for (_, fd) in all { Darwin.shutdown(fd, SHUT_RDWR) }
    }
}

private func connectUnix(_ path: String) -> Int32? {
    let fd = Darwin.socket(AF_UNIX, SOCK_STREAM, 0)
    guard fd >= 0 else { return nil }
    var addr = sockaddr_un()
    addr.sun_family = sa_family_t(AF_UNIX)
    let bytes = Array(path.utf8)
    guard bytes.count < MemoryLayout.size(ofValue: addr.sun_path) else {
        Darwin.close(fd)
        return nil
    }
    withUnsafeMutableBytes(of: &addr.sun_path) { buf in
        buf.copyBytes(from: bytes)
        buf[bytes.count] = 0
    }
    let rc = withUnsafePointer(to: &addr) {
        $0.withMemoryRebound(to: sockaddr.self, capacity: 1) {
            Darwin.connect(fd, $0, socklen_t(MemoryLayout<sockaddr_un>.size))
        }
    }
    if rc != 0 {
        Darwin.close(fd)
        return nil
    }
    var one: Int32 = 1
    _ = setsockopt(fd, SOL_SOCKET, SO_NOSIGPIPE, &one, socklen_t(MemoryLayout<Int32>.size))
    return fd
}

/// Copies src to dst until EOF or an error, then half-closes dst.
private func pump(from src: Int32, to dst: Int32) {
    var buf = [UInt8](repeating: 0, count: 64 * 1024)
    loop: while true {
        let n = buf.withUnsafeMutableBytes { Darwin.read(src, $0.baseAddress, $0.count) }
        if n < 0 && errno == EINTR { continue }
        if n <= 0 { break }
        var off = 0
        while off < n {
            let w = buf.withUnsafeBytes { Darwin.write(dst, $0.baseAddress! + off, n - off) }
            if w < 0 && errno == EINTR { continue }
            if w <= 0 { break loop }
            off += w
        }
    }
    Darwin.shutdown(dst, SHUT_WR)
}
