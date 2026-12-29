# Copy to env.sh (ignored by Git) and edit. Sourced by hack/linux-port/common.sh.
# Do not commit host addresses, subscription IDs or credentials.

# SSH client config for the disposable Linux MSHV host, e.g. the one written by
# uvmtester's scripts/azure-linux-dev/enable-ssh.sh.
LP_SSH_CONFIG=/path/to/ssh_config
# Host alias inside that config.
LP_SSH_HOST=uvmtester
# Working directory on the remote host, relative to its home directory.
# LP_REMOTE_DIR=hcsshim-linux-port
# Local clone of github.com/microsoft/openvmm, for build-openvmm.sh.
# LP_OPENVMM_SRC=/path/to/openvmm
