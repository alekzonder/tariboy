//! Transactional installation of a published server release through one
//! authenticated OpenSSH ControlMaster. The server downloads the release
//! archive itself; the Desktop app sends only fixed scripts.

use crate::ssh::{self, ControlCommand, Operation, OutputEvent, OutputSink};
use serde::{Deserialize, Serialize};
use std::path::Path;
use std::time::Duration;

/// The GitHub releases root the server archives live under, the same default
/// `tariboy update` uses. TARIBOY_UPDATE_BASE_URL overrides both.
pub const DEFAULT_RELEASE_BASE_URL: &str = "https://github.com/alekzonder/tariboy/releases";

/// The budget for the server to fetch and unpack a release of about 100 MB.
const DOWNLOAD_TIMEOUT: Duration = Duration::from_secs(10 * 60);

const DOWNLOAD_SCRIPT: &[u8] = include_bytes!("remote-download.sh");

/// The published release a server downloads and installs.
#[derive(Debug, Clone)]
pub struct ServerRelease {
    pub version: String,
    /// The archive name, for example `tariboy_<version>_linux-x86_64.tar.gz`.
    pub archive: String,
    pub base_url: String,
}

/// release_base_url honours $TARIBOY_UPDATE_BASE_URL, the override
/// `tariboy update` reads, for a mirror or a test server.
pub fn release_base_url(getenv: &dyn Fn(&str) -> Option<String>) -> String {
    getenv("TARIBOY_UPDATE_BASE_URL")
        .filter(|value| !value.is_empty())
        .map(|value| value.trim_end_matches('/').to_string())
        .unwrap_or_else(|| DEFAULT_RELEASE_BASE_URL.to_string())
}

const CREATE_STAGE_SCRIPT: &[u8] = br#"set -eu
: "${HOME:?HOME is required}"
staging=${1-}
case "$staging" in
  .stage-*) ;;
  *) echo "invalid staging basename" >&2; exit 64 ;;
esac
case "${staging#.stage-}" in ""|*[!A-Za-z0-9-]*) exit 64 ;; esac
root=$HOME/.local/lib/tariboy
umask 077
mkdir -p "$root"
test ! -e "$root/$staging"
mkdir "$root/$staging"
"#;

const CLEANUP_STAGE_SCRIPT: &[u8] = br#"set -eu
: "${HOME:?HOME is required}"
staging=${1-}
case "$staging" in
  .stage-*) ;;
  *) exit 64 ;;
esac
case "${staging#.stage-}" in ""|*[!A-Za-z0-9-]*) exit 64 ;; esac
rm -rf "$HOME/.local/lib/tariboy/$staging"
"#;

const STATUS_SCRIPT: &[u8] = br#"set -eu
: "${HOME:?HOME is required}"
expected=${1-}
port=${2-}
case "$expected" in ""|*[!A-Za-z0-9._-]*|.*|*/*) exit 64 ;; esac
case "$port" in ""|*[!0-9]*) exit 64 ;; esac
cli=$HOME/.local/bin/tariboy
test "$("$cli" --version)" = "$expected"
if ! "$cli" daemon status --json >/dev/null 2>&1; then
  TARIBOY_HTTP_ADDR="127.0.0.1:$port" "$cli" daemon start >/dev/null
fi
exec "$cli" daemon status --json
"#;

const RESTART_STATUS_SCRIPT: &[u8] = br#"set -eu
: "${HOME:?HOME is required}"
expected=${1-}
port=${2-}
case "$expected" in ""|*[!A-Za-z0-9._-]*|.*|*/*) exit 64 ;; esac
case "$port" in ""|*[!0-9]*) exit 64 ;; esac
cli=$HOME/.local/bin/tariboy
test "$("$cli" --version)" = "$expected"
"$cli" daemon stop >/dev/null
TARIBOY_HTTP_ADDR="127.0.0.1:$port" "$cli" daemon start >/dev/null
exec "$cli" daemon status --json
"#;

/// Reports whether the server CLI can update itself with `--cleanup` and which
/// release the managed `tariboy` link points at.
const SERVER_UPDATE_PROBE_SCRIPT: &[u8] = br#"set -eu
: "${HOME:?HOME is required}"
cli=$HOME/.local/bin/tariboy
previous=
capable=false
if test -L "$cli"; then
  target=$(readlink "$cli")
  version=$(basename "$(dirname "$target")")
  case "$version" in
    ""|*[!A-Za-z0-9._-]*|.*|*/*) ;;
    *) test "$target" != "$HOME/.local/lib/tariboy/$version/tariboy" || previous=$version ;;
  esac
fi
if test -n "$previous" && "$cli" update --help 2>/dev/null | grep -q -e --cleanup; then
  capable=true
fi
printf '{"capable":%s,"previous":"%s"}\n' "$capable" "$previous"
"#;

/// The server downloads, verifies, installs and restarts on its own, then
/// deletes old releases.
const SERVER_UPDATE_SCRIPT: &[u8] = br#"set -eu
: "${HOME:?HOME is required}"
version=${1-}
port=${2-}
case "$version" in ""|*[!A-Za-z0-9._-]*|.*|*/*) exit 64 ;; esac
case "$port" in ""|*[!0-9]*) exit 64 ;; esac
TARIBOY_HTTP_ADDR="127.0.0.1:$port" exec "$HOME/.local/bin/tariboy" update "$version" --cleanup
"#;

const SERVER_UPDATE_TIMEOUT: Duration = Duration::from_secs(15 * 60);

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Result {
    pub state: String,
    pub version: String,
    pub http_addr: String,
    pub message: String,
}

pub struct VersionSwitch<'a> {
    pub next: &'a str,
    pub previous: &'a str,
}

#[derive(Debug, Deserialize)]
pub struct StagedRelease {
    pub previous: String,
    version: String,
}

#[derive(Debug, Deserialize)]
pub struct ServerUpdateProbe {
    pub capable: bool,
    pub previous: String,
}

#[derive(Debug, Deserialize)]
struct DaemonStatus {
    version: String,
    #[serde(default)]
    http_addr: String,
}

#[derive(Debug, Deserialize)]
struct Activation {
    previous: String,
    version: String,
}

trait Remote {
    fn run(
        &self,
        remote_args: &[String],
        stdin: &[u8],
        timeout: Duration,
        sink: OutputSink,
    ) -> std::result::Result<String, ssh::SshError>;
}

struct SshRemote<'a> {
    transport: &'a ssh::Transport,
    operation: &'a Operation,
    alias: &'a str,
    socket: &'a Path,
}

impl Remote for SshRemote<'_> {
    fn run(
        &self,
        remote_args: &[String],
        stdin: &[u8],
        timeout: Duration,
        sink: OutputSink,
    ) -> std::result::Result<String, ssh::SshError> {
        let args = remote_args.iter().map(String::as_str).collect::<Vec<_>>();
        self.transport.run_control(
            self.operation,
            ControlCommand {
                alias: self.alias,
                socket: self.socket,
                remote_args: &args,
                stdin,
                timeout,
            },
            sink,
        )
    }
}

pub fn run(
    transport: &ssh::Transport,
    operation: &Operation,
    alias: &str,
    socket: &Path,
    bundle: &ServerRelease,
    remote_port: u16,
    sink: OutputSink,
) -> std::result::Result<Result, ssh::SshError> {
    let remote = SshRemote {
        transport,
        operation,
        alias,
        socket,
    };
    run_with(&remote, operation, bundle, remote_port, sink)
}

pub fn stage(
    transport: &ssh::Transport,
    operation: &Operation,
    alias: &str,
    socket: &Path,
    bundle: &ServerRelease,
    sink: OutputSink,
) -> std::result::Result<StagedRelease, ssh::SshError> {
    let remote = SshRemote {
        transport,
        operation,
        alias,
        socket,
    };
    stage_with(&remote, operation, bundle, sink)
}

fn stage_with(
    remote: &dyn Remote,
    operation: &Operation,
    bundle: &ServerRelease,
    sink: OutputSink,
) -> std::result::Result<StagedRelease, ssh::SshError> {
    validate_release(bundle)?;
    let staging = format!(".stage-{}", uuid::Uuid::new_v4().simple());
    phase(operation, &sink, "stage");
    remote.run(
        &shell_args(&staging),
        CREATE_STAGE_SCRIPT,
        Duration::from_secs(20),
        sink.clone(),
    )?;
    let result = (|| {
        download(remote, operation, bundle, &staging, &sink)?;
        phase(operation, &sink, "stage_release");
        let output = remote.run(
            &[
                "sh".into(),
                "-s".into(),
                "--".into(),
                bundle.version.clone(),
                staging.clone(),
                "stage".into(),
            ],
            include_bytes!("remote-install.sh"),
            Duration::from_secs(60),
            sink.clone(),
        )?;
        let staged: StagedRelease =
            serde_json::from_str(&output).map_err(|error| ssh::SshError {
                code: "remote_stage_invalid".into(),
                message: format!("parse remote stage result: {error}"),
            })?;
        validate_version(&staged.version)?;
        if staged.version != bundle.version {
            return Err(ssh::SshError {
                code: "remote_stage_invalid".into(),
                message: "remote stage returned a different version".into(),
            });
        }
        if !staged.previous.is_empty() {
            validate_version(&staged.previous)?;
        }
        Ok(staged)
    })();
    if result.is_err() {
        let _ = remote.run(
            &shell_args(&staging),
            CLEANUP_STAGE_SCRIPT,
            Duration::from_secs(10),
            sink,
        );
    }
    result
}

pub fn activate_and_restart(
    transport: &ssh::Transport,
    operation: &Operation,
    alias: &str,
    socket: &Path,
    versions: VersionSwitch<'_>,
    remote_port: u16,
    sink: OutputSink,
) -> std::result::Result<Result, ssh::SshError> {
    validate_version(versions.next)?;
    if !versions.previous.is_empty() {
        validate_version(versions.previous)?;
    }
    let remote = SshRemote {
        transport,
        operation,
        alias,
        socket,
    };
    activate_restart_with(
        &remote,
        operation,
        versions.next,
        versions.previous,
        remote_port,
        sink,
    )
}

fn activate_restart_with(
    remote: &dyn Remote,
    operation: &Operation,
    version: &str,
    previous_version: &str,
    remote_port: u16,
    sink: OutputSink,
) -> std::result::Result<Result, ssh::SshError> {
    validate_version(version)?;
    if !previous_version.is_empty() {
        validate_version(previous_version)?;
    }
    let versions = VersionSwitch {
        next: version,
        previous: previous_version,
    };
    let activation = match switch_release(
        remote,
        operation,
        SwitchMode::Activate,
        version,
        previous_version,
        sink.clone(),
    ) {
        Ok(activation) => activation,
        Err(error) => {
            return rollback_after_update_failure(
                remote,
                operation,
                versions,
                SwitchMode::Rollback,
                remote_port,
                sink,
                error,
            );
        }
    };
    if activation.previous != previous_version {
        return rollback_after_update_failure(
            remote,
            operation,
            VersionSwitch {
                next: version,
                previous: &activation.previous,
            },
            SwitchMode::Rollback,
            remote_port,
            sink,
            ssh::SshError {
                code: "remote_activate_invalid".into(),
                message: format!(
                    "remote activation reported previous version {:?}, expected {:?}",
                    activation.previous, previous_version
                ),
            },
        );
    }
    phase(operation, &sink, "restart");
    match restart(remote, version, remote_port, sink.clone()) {
        Ok(result) if result.version == version => Ok(result),
        Ok(result) => rollback_after_update_failure(
            remote,
            operation,
            versions,
            SwitchMode::Recover,
            remote_port,
            sink,
            ssh::SshError {
                code: "version_mismatch".into(),
                message: format!(
                    "remote daemon reports {}, expected {version}",
                    result.version
                ),
            },
        ),
        Err(error) => rollback_after_update_failure(
            remote,
            operation,
            versions,
            SwitchMode::Recover,
            remote_port,
            sink,
            error,
        ),
    }
}

enum SwitchMode {
    Activate,
    Rollback,
    Recover,
}

fn switch_release(
    remote: &dyn Remote,
    operation: &Operation,
    mode: SwitchMode,
    version: &str,
    expected_previous: &str,
    sink: OutputSink,
) -> std::result::Result<Activation, ssh::SshError> {
    validate_version(version)?;
    if !expected_previous.is_empty() {
        validate_version(expected_previous)?;
    }
    let (step, mode) = match mode {
        SwitchMode::Activate => ("activate", "activate"),
        SwitchMode::Rollback => ("rollback", "rollback"),
        // A restart may already have migrated schedules. Require the complete
        // Scheduler payload under the installer lock before switching back.
        SwitchMode::Recover => ("rollback", "activate"),
    };
    phase(operation, &sink, step);
    let token = format!(".stage-{}", uuid::Uuid::new_v4().simple());
    let output = remote.run(
        &[
            "sh".into(),
            "-s".into(),
            "--".into(),
            version.into(),
            token,
            mode.into(),
            expected_previous.into(),
        ],
        include_bytes!("remote-install.sh"),
        Duration::from_secs(60),
        sink,
    )?;
    let activation: Activation = serde_json::from_str(&output).map_err(|error| ssh::SshError {
        code: "remote_activate_invalid".into(),
        message: format!("parse remote activation result: {error}"),
    })?;
    if activation.version != version {
        return Err(ssh::SshError {
            code: "remote_activate_invalid".into(),
            message: "remote activation returned a different version".into(),
        });
    }
    if !activation.previous.is_empty() {
        validate_version(&activation.previous)?;
    }
    Ok(activation)
}

fn restart(
    remote: &dyn Remote,
    version: &str,
    remote_port: u16,
    sink: OutputSink,
) -> std::result::Result<Result, ssh::SshError> {
    validate_version(version)?;
    let output = remote.run(
        &[
            "sh".into(),
            "-s".into(),
            "--".into(),
            version.into(),
            remote_port.to_string(),
        ],
        RESTART_STATUS_SCRIPT,
        Duration::from_secs(30),
        sink,
    )?;
    parse_result(&output, version)
}

fn rollback_after_update_failure(
    remote: &dyn Remote,
    operation: &Operation,
    versions: VersionSwitch<'_>,
    mode: SwitchMode,
    remote_port: u16,
    sink: OutputSink,
    original: ssh::SshError,
) -> std::result::Result<Result, ssh::SshError> {
    let VersionSwitch {
        next: failed_version,
        previous: previous_version,
    } = versions;
    if previous_version.is_empty() || previous_version == failed_version {
        return Err(original);
    }
    if let Err(error) = switch_release(
        remote,
        operation,
        mode,
        previous_version,
        failed_version,
        sink.clone(),
    ) {
        return Err(ssh::SshError {
            code: original.code,
            message: format!(
                "{}; rollback to {previous_version} failed: {}. If Scheduler migration may have begun, restore the pre-upgrade backup before starting a release without Scheduler.",
                original.message, error.message
            ),
        });
    }
    let failure = match restart(remote, previous_version, remote_port, sink) {
        Ok(result) if result.version == previous_version => return Err(original),
        Ok(result) => format!(
            "daemon reported {}, expected {previous_version}",
            result.version
        ),
        Err(error) => error.message,
    };
    Err(ssh::SshError {
        code: original.code,
        message: format!(
            "{}; rollback to {previous_version} also failed: {failure}",
            original.message
        ),
    })
}

pub fn probe_server_update(
    transport: &ssh::Transport,
    operation: &Operation,
    alias: &str,
    socket: &Path,
    sink: OutputSink,
) -> std::result::Result<ServerUpdateProbe, ssh::SshError> {
    let remote = SshRemote {
        transport,
        operation,
        alias,
        socket,
    };
    probe_server_update_with(&remote, sink)
}

fn probe_server_update_with(
    remote: &dyn Remote,
    sink: OutputSink,
) -> std::result::Result<ServerUpdateProbe, ssh::SshError> {
    let output = remote.run(
        &["sh".into(), "-s".into()],
        SERVER_UPDATE_PROBE_SCRIPT,
        Duration::from_secs(20),
        sink,
    )?;
    let probe: ServerUpdateProbe =
        serde_json::from_str(&output).map_err(|error| ssh::SshError {
            code: "remote_probe_invalid".into(),
            message: format!("parse remote update probe: {error}"),
        })?;
    if !probe.previous.is_empty() {
        validate_version(&probe.previous)?;
    }
    Ok(probe)
}

/// Updates the host with `tariboy update VERSION --cleanup` run on the server
/// itself. Recovery after a switch requires a complete previous release.
pub fn update_on_server(
    transport: &ssh::Transport,
    operation: &Operation,
    alias: &str,
    socket: &Path,
    versions: VersionSwitch<'_>,
    remote_port: u16,
    sink: OutputSink,
) -> std::result::Result<Result, ssh::SshError> {
    let remote = SshRemote {
        transport,
        operation,
        alias,
        socket,
    };
    update_on_server_with(&remote, operation, versions, remote_port, sink)
}

fn update_on_server_with(
    remote: &dyn Remote,
    operation: &Operation,
    versions: VersionSwitch<'_>,
    remote_port: u16,
    sink: OutputSink,
) -> std::result::Result<Result, ssh::SshError> {
    validate_version(versions.next)?;
    if !versions.previous.is_empty() {
        validate_version(versions.previous)?;
    }
    let version_args = |script_version: &str| -> Vec<String> {
        vec![
            "sh".into(),
            "-s".into(),
            "--".into(),
            script_version.into(),
            remote_port.to_string(),
        ]
    };
    let result = (|| {
        phase(operation, &sink, "download");
        remote.run(
            &version_args(versions.next),
            SERVER_UPDATE_SCRIPT,
            SERVER_UPDATE_TIMEOUT,
            sink.clone(),
        )?;
        phase(operation, &sink, "status");
        let output = remote.run(
            &version_args(versions.next),
            STATUS_SCRIPT,
            Duration::from_secs(30),
            sink.clone(),
        )?;
        let result = parse_result(&output, versions.next)?;
        if result.version != versions.next {
            return Err(ssh::SshError {
                code: "version_mismatch".into(),
                message: format!(
                    "remote daemon reports {}, expected {}",
                    result.version, versions.next
                ),
            });
        }
        Ok(result)
    })();
    let error = match result {
        Ok(result) => return Ok(result),
        Err(error) => error,
    };
    // Only a host whose links already moved to the new release needs a rollback.
    match probe_server_update_with(remote, sink.clone()) {
        Ok(probe) if probe.previous == versions.next && versions.previous != versions.next => {
            rollback_after_update_failure(
                remote,
                operation,
                versions,
                SwitchMode::Recover,
                remote_port,
                sink,
                error,
            )
        }
        _ => Err(error),
    }
}

fn run_with(
    remote: &dyn Remote,
    operation: &Operation,
    bundle: &ServerRelease,
    remote_port: u16,
    sink: OutputSink,
) -> std::result::Result<Result, ssh::SshError> {
    validate_release(bundle)?;
    let staging = format!(".stage-{}", uuid::Uuid::new_v4().simple());
    phase(operation, &sink, "stage");
    remote.run(
        &shell_args(&staging),
        CREATE_STAGE_SCRIPT,
        Duration::from_secs(20),
        sink.clone(),
    )?;

    let result = (|| {
        download(remote, operation, bundle, &staging, &sink)?;

        phase(operation, &sink, "verify_install");
        remote.run(
            &[
                "sh".into(),
                "-s".into(),
                "--".into(),
                bundle.version.clone(),
                staging.clone(),
            ],
            include_bytes!("remote-install.sh"),
            Duration::from_secs(60),
            sink.clone(),
        )?;

        phase(operation, &sink, "status");
        let output = remote.run(
            &[
                "sh".into(),
                "-s".into(),
                "--".into(),
                bundle.version.clone(),
                remote_port.to_string(),
            ],
            STATUS_SCRIPT,
            Duration::from_secs(30),
            sink.clone(),
        )?;
        parse_result(&output, &bundle.version)
    })();

    if result.is_err() {
        let _ = remote.run(
            &shell_args(&staging),
            CLEANUP_STAGE_SCRIPT,
            Duration::from_secs(10),
            sink,
        );
    }
    result
}

/// download has the server fetch, verify and unpack the release archive into
/// `staging`. The script validates every argument again on the server.
fn download(
    remote: &dyn Remote,
    operation: &Operation,
    bundle: &ServerRelease,
    staging: &str,
    sink: &OutputSink,
) -> std::result::Result<(), ssh::SshError> {
    phase(operation, sink, "download");
    remote.run(
        &[
            "sh".into(),
            "-s".into(),
            "--".into(),
            bundle.version.clone(),
            staging.to_string(),
            bundle.archive.clone(),
            bundle.base_url.clone(),
        ],
        DOWNLOAD_SCRIPT,
        DOWNLOAD_TIMEOUT,
        sink.clone(),
    )?;
    Ok(())
}

fn shell_args(value: &str) -> Vec<String> {
    vec!["sh".into(), "-s".into(), "--".into(), value.to_string()]
}

fn phase(operation: &Operation, sink: &OutputSink, name: &str) {
    sink(OutputEvent {
        operation_id: operation.id.clone(),
        host_id: operation.host_id.clone(),
        stream: "phase".into(),
        text: name.into(),
        prompt: None,
    });
}

fn parse_result(output: &str, expected: &str) -> std::result::Result<Result, ssh::SshError> {
    let mut documents = serde_json::Deserializer::from_str(output).into_iter::<DaemonStatus>();
    let status = documents
        .next()
        .ok_or_else(|| invalid_status("remote status returned no JSON"))?
        .map_err(|error| invalid_status(&format!("parse remote status: {error}")))?;
    if documents.next().is_some() {
        return Err(invalid_status(
            "remote status returned more than one JSON document",
        ));
    }
    let mismatch = status.version != expected;
    Ok(Result {
        state: if mismatch { "degraded" } else { "ready" }.into(),
        version: status.version,
        http_addr: status.http_addr,
        message: if mismatch {
            "version_mismatch".into()
        } else {
            String::new()
        },
    })
}

fn invalid_status(message: &str) -> ssh::SshError {
    ssh::SshError {
        code: "remote_status_invalid".into(),
        message: message.into(),
    }
}

/// validate_release applies the argument rules of remote-download.sh before
/// the arguments reach the remote shell.
fn validate_release(bundle: &ServerRelease) -> std::result::Result<(), ssh::SshError> {
    validate_version(&bundle.version)?;
    let url = &bundle.base_url;
    let rest = url
        .strip_prefix("https://")
        .or_else(|| url.strip_prefix("http://127.0.0.1:"));
    if !matches!(rest, Some(rest) if !rest.is_empty())
        || !url
            .bytes()
            .all(|byte| byte.is_ascii_alphanumeric() || b"._~:/-".contains(&byte))
    {
        return Err(ssh::SshError {
            code: "invalid_release_url".into(),
            message: format!(
                "release base URL must be https:// (or http://127.0.0.1: for tests) with only letters, digits and ._~:/-, found {url:?}"
            ),
        });
    }
    Ok(())
}

fn validate_version(version: &str) -> std::result::Result<(), ssh::SshError> {
    if version.is_empty()
        || version.len() > 128
        || version.starts_with('.')
        || !version
            .bytes()
            .all(|byte| byte.is_ascii_alphanumeric() || matches!(byte, b'.' | b'_' | b'-'))
    {
        return Err(ssh::SshError {
            code: "invalid_version".into(),
            message: "version must be 1-128 ASCII letters, digits, '.', '_' or '-'".into(),
        });
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::bundle::{linked_binaries, BINARIES};
    use std::sync::Mutex;
    use std::{fs, process::Command};

    #[derive(Default)]
    struct FakeRemote {
        calls: Mutex<Vec<String>>,
        fail: Mutex<Option<String>>,
        fail_restart_version: Mutex<Option<String>>,
        invalid_activate_version: Mutex<Option<String>>,
        wrong_restart_version: Mutex<Option<String>>,
        activation_previous: Mutex<Option<String>>,
        status: Mutex<String>,
        download_timeout: Mutex<Option<Duration>>,
        links_version: Mutex<String>,
        pre_scheduler_release: bool,
    }

    impl FakeRemote {
        fn failing(step: &str) -> Self {
            Self {
                fail: Mutex::new(Some(step.into())),
                status: Mutex::new(r#"{"version":"0.9.0","http_addr":"127.0.0.1:9990"}"#.into()),
                ..Self::default()
            }
        }

        fn calls(&self) -> Vec<String> {
            self.calls.lock().unwrap().clone()
        }

        fn download_timeout(&self) -> Duration {
            self.download_timeout
                .lock()
                .unwrap()
                .expect("download was called")
        }
    }

    impl Remote for FakeRemote {
        fn run(
            &self,
            args: &[String],
            stdin: &[u8],
            timeout: Duration,
            _sink: OutputSink,
        ) -> std::result::Result<String, ssh::SshError> {
            let kind = if stdin == CREATE_STAGE_SCRIPT {
                "stage"
            } else if stdin == DOWNLOAD_SCRIPT {
                *self.download_timeout.lock().unwrap() = Some(timeout);
                "download"
            } else if stdin == CLEANUP_STAGE_SCRIPT {
                "cleanup"
            } else if stdin == include_bytes!("remote-install.sh") {
                match args.get(5).map(String::as_str) {
                    Some("stage") => "stage_release",
                    Some("activate") => "activate",
                    Some("rollback") => "rollback",
                    _ => "verify_install",
                }
            } else if stdin == RESTART_STATUS_SCRIPT {
                "restart"
            } else if stdin == SERVER_UPDATE_PROBE_SCRIPT {
                "probe"
            } else if stdin == SERVER_UPDATE_SCRIPT {
                "server_update"
            } else {
                "status"
            };
            self.calls
                .lock()
                .unwrap()
                .push(format!("run:{kind}:{}", args.join("|")));
            if self.fail.lock().unwrap().as_deref() == Some(kind) {
                return Err(ssh::SshError {
                    code: "test_failure".into(),
                    message: kind.into(),
                });
            }
            if kind == "restart"
                && self.fail_restart_version.lock().unwrap().as_deref()
                    == args.get(3).map(String::as_str)
            {
                return Err(ssh::SshError {
                    code: "restart_failed".into(),
                    message: format!("restart {} failed", args[3]),
                });
            }
            if matches!(kind, "activate" | "rollback") {
                let version = args.get(3).cloned().unwrap_or_default();
                let previous = self
                    .activation_previous
                    .lock()
                    .unwrap()
                    .clone()
                    .unwrap_or_else(|| if version == "old" { "new" } else { "old" }.into());
                if args.get(6).map(String::as_str) != Some(previous.as_str()) {
                    return Err(ssh::SshError {
                        code: "release_conflict".into(),
                        message: format!("current {previous}, expected {:?}", args.get(6)),
                    });
                }
                if kind == "activate" && version == "old" && self.pre_scheduler_release {
                    return Err(ssh::SshError {
                        code: "test_failure".into(),
                        message: "missing release payload: tariboy-module-scheduler".into(),
                    });
                }
                if self.invalid_activate_version.lock().unwrap().as_deref()
                    == Some(version.as_str())
                {
                    return Ok("verification noise\n{}".into());
                }
                return Ok(format!(
                    r#"{{"previous":"{previous}","version":"{version}"}}"#
                ));
            }
            if kind == "probe" {
                let links = self.links_version.lock().unwrap().clone();
                Ok(format!(r#"{{"capable":true,"previous":"{links}"}}"#))
            } else if kind == "status" {
                Ok(self.status.lock().unwrap().clone())
            } else if kind == "restart" {
                let version = args.get(3).cloned().unwrap_or_default();
                let reported = self
                    .wrong_restart_version
                    .lock()
                    .unwrap()
                    .clone()
                    .unwrap_or_else(|| version.clone());
                Ok(format!(
                    r#"{{"version":"{reported}","http_addr":"127.0.0.1:9990"}}"#
                ))
            } else if kind == "stage_release" {
                let version = args.get(3).cloned().unwrap_or_default();
                Ok(format!(r#"{{"previous":"old","version":"{version}"}}"#))
            } else {
                Ok(String::new())
            }
        }
    }

    fn fixture() -> (tempfile::TempDir, ServerRelease, Operation, OutputSink) {
        let dir = tempfile::tempdir().unwrap();
        let bundle = ServerRelease {
            version: "0.9.0".into(),
            archive: "tariboy_0.9.0_linux-x86_64.tar.gz".into(),
            base_url: DEFAULT_RELEASE_BASE_URL.into(),
        };
        let (_tx, rx) = std::sync::mpsc::sync_channel(1);
        let operation = Operation {
            id: "op".into(),
            host_id: "host".into(),
            replies: rx,
            cancel: ssh::CancelToken::default(),
        };
        let sink: OutputSink = std::sync::Arc::new(|_| {});
        (dir, bundle, operation, sink)
    }

    #[test]
    fn release_base_url_defaults_to_github_and_honours_the_override() {
        assert_eq!(
            release_base_url(&|_| None),
            "https://github.com/alekzonder/tariboy/releases"
        );
        assert_eq!(
            release_base_url(&|_| Some(String::new())),
            DEFAULT_RELEASE_BASE_URL
        );
        assert_eq!(
            release_base_url(&|key| (key == "TARIBOY_UPDATE_BASE_URL")
                .then(|| "https://mirror.example/releases/".to_string())),
            "https://mirror.example/releases"
        );
    }

    // The remote login shell parses the arguments, so an unsafe base URL must
    // never reach SSH.
    #[test]
    fn rejects_unsafe_release_urls_before_running_ssh() {
        for base_url in [
            "http://example.com",
            "ftp://example.com",
            "https://example.com/$(id)",
            "https://example.com/a;b",
            "https://example.com/a b",
            "https://",
            "",
        ] {
            let (_dir, mut bundle, operation, sink) = fixture();
            bundle.base_url = base_url.into();
            let remote = FakeRemote::default();
            let error = run_with(&remote, &operation, &bundle, 9990, sink.clone()).unwrap_err();
            assert_eq!(error.code, "invalid_release_url", "{base_url}");
            let error = stage_with(&remote, &operation, &bundle, sink).unwrap_err();
            assert_eq!(error.code, "invalid_release_url", "{base_url}");
            assert!(remote.calls().is_empty(), "{base_url}");
        }
        let (_dir, mut bundle, operation, sink) = fixture();
        bundle.base_url = "http://127.0.0.1:8080/releases".into();
        assert!(stage_with(&FakeRemote::default(), &operation, &bundle, sink).is_ok());
    }

    #[test]
    fn install_and_update_download_on_the_server_with_one_budget() {
        let (_dir, bundle, operation, sink) = fixture();
        let install = FakeRemote {
            status: Mutex::new(r#"{"version":"0.9.0","http_addr":"127.0.0.1:9990"}"#.into()),
            ..FakeRemote::default()
        };
        run_with(&install, &operation, &bundle, 9990, sink.clone()).unwrap();
        assert_eq!(install.download_timeout(), DOWNLOAD_TIMEOUT);

        let update = FakeRemote::default();
        stage_with(&update, &operation, &bundle, sink).unwrap();
        assert_eq!(update.download_timeout(), DOWNLOAD_TIMEOUT);
        assert_eq!(DOWNLOAD_TIMEOUT, Duration::from_secs(600));
    }

    #[test]
    fn exact_phase_order_and_versioned_install_contract() {
        let (_dir, bundle, operation, _sink) = fixture();
        let remote = FakeRemote {
            status: Mutex::new(r#"{"version":"0.9.0","http_addr":"127.0.0.1:9990"}"#.into()),
            ..FakeRemote::default()
        };
        let phases = std::sync::Arc::new(Mutex::new(Vec::new()));
        let captured = phases.clone();
        let sink: OutputSink = std::sync::Arc::new(move |event| {
            if event.stream == "phase" {
                captured.lock().unwrap().push(event.text);
            }
        });
        let result = run_with(&remote, &operation, &bundle, 9990, sink).unwrap();
        assert_eq!(result.version, "0.9.0");
        assert_eq!(
            *phases.lock().unwrap(),
            ["stage", "download", "verify_install", "status"]
        );
        let calls = remote.calls();
        assert_eq!(calls.len(), 4);
        assert!(calls[0].starts_with("run:stage:sh|-s|--|.stage-"));
        let staging = calls[0].rsplit('|').next().unwrap();
        assert_eq!(
            calls[1],
            format!("run:download:sh|-s|--|0.9.0|{staging}|tariboy_0.9.0_linux-x86_64.tar.gz|https://github.com/alekzonder/tariboy/releases")
        );
        assert_eq!(
            calls[2],
            format!("run:verify_install:sh|-s|--|0.9.0|{staging}")
        );
        assert_eq!(calls[3], "run:status:sh|-s|--|0.9.0|9990");
    }

    #[test]
    fn download_and_verification_failures_roll_back_only_staging() {
        for step in ["download", "verify_install"] {
            let (_dir, bundle, operation, sink) = fixture();
            let remote = FakeRemote::failing(step);
            assert!(run_with(&remote, &operation, &bundle, 9990, sink).is_err());
            let calls = remote.calls();
            assert!(calls
                .last()
                .unwrap()
                .starts_with("run:cleanup:sh|-s|--|.stage-"));
            assert!(calls.iter().all(|call| !call.contains("rm-current")));
        }
    }

    #[test]
    fn update_stages_release_before_activation() {
        let (_dir, bundle, operation, sink) = fixture();
        let remote = FakeRemote::default();

        stage_with(&remote, &operation, &bundle, sink).unwrap();

        let calls = remote.calls();
        assert!(calls[0].starts_with("run:stage:"));
        assert!(calls[1].starts_with("run:download:sh|-s|--|0.9.0|.stage-"));
        assert!(calls[2].contains("run:stage_release:sh|-s|--|0.9.0|.stage-"));
        assert!(calls[2].ends_with("|stage"));
        assert!(calls.iter().all(|call| !call.contains("activate")));
    }

    #[test]
    fn update_restart_failure_reactivates_and_restarts_previous_version() {
        let (_dir, _bundle, operation, sink) = fixture();
        let remote = FakeRemote {
            fail_restart_version: Mutex::new(Some("new".into())),
            ..FakeRemote::default()
        };

        let error =
            activate_restart_with(&remote, &operation, "new", "old", 9990, sink).unwrap_err();

        assert_eq!(error.code, "restart_failed");
        let calls = remote.calls();
        assert!(calls[0].contains("run:activate:sh|-s|--|new|.stage-"));
        assert!(calls[0].ends_with("|activate|old"));
        assert!(calls[1].contains("run:restart:sh|-s|--|new|9990"));
        assert!(calls[2].contains("run:activate:sh|-s|--|old|.stage-"));
        assert!(calls[3].contains("run:restart:sh|-s|--|old|9990"));
    }

    #[test]
    fn update_uses_the_staged_symlink_version_not_the_running_daemon_version() {
        let (_dir, _bundle, operation, sink) = fixture();
        let remote = FakeRemote {
            activation_previous: Mutex::new(Some("new".into())),
            ..FakeRemote::default()
        };

        let result = activate_restart_with(&remote, &operation, "new", "new", 9990, sink).unwrap();

        assert_eq!(result.version, "new");
        assert_eq!(remote.calls().len(), 2);
    }

    #[test]
    fn failed_same_version_activation_does_not_retry_in_rollback_mode() {
        let (_dir, _bundle, operation, sink) = fixture();
        let remote = FakeRemote::failing("activate");
        let error =
            activate_restart_with(&remote, &operation, "new", "new", 9990, sink).unwrap_err();
        assert_eq!(error.code, "test_failure");
        let calls = remote.calls();
        assert!(calls[0].ends_with("|activate|new"));
        assert_eq!(calls.len(), 1);
    }

    #[test]
    fn malformed_post_switch_activation_output_rolls_back_known_previous_version() {
        let (_dir, _bundle, operation, sink) = fixture();
        let remote = FakeRemote {
            invalid_activate_version: Mutex::new(Some("new".into())),
            ..FakeRemote::default()
        };

        let error =
            activate_restart_with(&remote, &operation, "new", "old", 9990, sink).unwrap_err();

        assert_eq!(error.code, "remote_activate_invalid");
        let calls = remote.calls();
        assert!(calls[0].contains("run:activate:sh|-s|--|new|.stage-"));
        assert!(calls[1].contains("run:rollback:sh|-s|--|old|.stage-"));
        assert!(calls[2].contains("run:restart:sh|-s|--|old|9990"));
    }

    #[test]
    fn rollback_rejects_daemon_reporting_the_wrong_previous_version() {
        let (_dir, _bundle, operation, sink) = fixture();
        let remote = FakeRemote {
            fail_restart_version: Mutex::new(Some("new".into())),
            wrong_restart_version: Mutex::new(Some("unexpected".into())),
            ..FakeRemote::default()
        };

        let error =
            activate_restart_with(&remote, &operation, "new", "old", 9990, sink).unwrap_err();

        assert_eq!(error.code, "restart_failed");
        assert!(error.message.contains("rollback to old also failed"));
        assert!(error.message.contains("reported unexpected"));
    }

    #[test]
    fn status_requires_exactly_one_valid_json_document() {
        assert!(parse_result("", "x").is_err());
        assert!(parse_result("{}", "x").is_err());
        assert!(parse_result(r#"{"version":"x","http_addr":""} {}"#, "x").is_err());
        let mismatch =
            parse_result(r#"{"version":"old","http_addr":"127.0.0.1:9990"}"#, "new").unwrap();
        assert_eq!(mismatch.state, "degraded");
        assert_eq!(mismatch.message, "version_mismatch");
    }

    #[test]
    fn rejects_remote_shell_metacharacters_in_versions_before_running_ssh() {
        let (_dir, bundle, operation, sink) = fixture();
        let remote = FakeRemote::default();
        for version in ["bad;touch /tmp/pwn", "$(id)", "-oProxyCommand=x", ".hidden"] {
            assert!(
                activate_restart_with(&remote, &operation, version, "old", 9990, sink.clone())
                    .is_err()
            );
        }
        assert!(remote.calls().is_empty());

        let mut unsafe_bundle = bundle;
        unsafe_bundle.version = "1.0;id".into();
        assert!(stage_with(&remote, &operation, &unsafe_bundle, sink).is_err());
        assert!(remote.calls().is_empty());
    }

    fn server_remote(status_version: &str, links: &str, fail: Option<&str>) -> FakeRemote {
        FakeRemote {
            fail: Mutex::new(fail.map(str::to_string)),
            status: Mutex::new(format!(
                r#"{{"version":"{status_version}","http_addr":"127.0.0.1:9990"}}"#
            )),
            links_version: Mutex::new(links.into()),
            ..FakeRemote::default()
        }
    }

    const NEW_FROM_OLD: VersionSwitch<'static> = VersionSwitch {
        next: "new",
        previous: "old",
    };

    #[test]
    fn server_update_runs_tariboy_update_with_cleanup_and_uploads_nothing() {
        let script = std::str::from_utf8(SERVER_UPDATE_SCRIPT).unwrap();
        assert!(script.contains(r#"update "$version" --cleanup"#));
        assert!(script.contains(r#"TARIBOY_HTTP_ADDR="127.0.0.1:$port""#));

        let (_dir, _bundle, operation, _sink) = fixture();
        let remote = server_remote("new", "new", None);
        let phases = std::sync::Arc::new(Mutex::new(Vec::new()));
        let captured = phases.clone();
        let sink: OutputSink = std::sync::Arc::new(move |event| {
            if event.stream == "phase" {
                captured.lock().unwrap().push(event.text);
            }
        });

        let result = update_on_server_with(&remote, &operation, NEW_FROM_OLD, 9990, sink).unwrap();

        assert_eq!(result.version, "new");
        assert_eq!(*phases.lock().unwrap(), ["download", "status"]);
        assert_eq!(
            remote.calls(),
            [
                "run:server_update:sh|-s|--|new|9990",
                "run:status:sh|-s|--|new|9990"
            ]
        );
    }

    #[test]
    fn server_update_failure_after_the_switch_rolls_back_to_previous() {
        let (_dir, _bundle, operation, sink) = fixture();
        let remote = server_remote("new", "new", Some("server_update"));

        let error =
            update_on_server_with(&remote, &operation, NEW_FROM_OLD, 9990, sink).unwrap_err();

        assert_eq!(error.code, "test_failure");
        let calls = remote.calls();
        assert_eq!(calls[1], "run:probe:sh|-s");
        assert!(calls[2].contains("run:activate:sh|-s|--|old|.stage-"));
        assert!(calls[2].ends_with("|activate|new"));
        assert_eq!(calls[3], "run:restart:sh|-s|--|old|9990");
    }

    #[test]
    fn failed_status_after_migration_never_restarts_a_pre_scheduler_release() {
        let (_dir, _bundle, operation, sink) = fixture();
        let remote = FakeRemote {
            pre_scheduler_release: true,
            ..server_remote("new", "new", Some("status"))
        };

        let error =
            update_on_server_with(&remote, &operation, NEW_FROM_OLD, 9990, sink).unwrap_err();

        assert_eq!(error.code, "test_failure");
        assert!(error.message.contains("pre-upgrade backup"));
        let calls = remote.calls();
        assert_eq!(calls.len(), 4);
        assert!(calls[3].ends_with("|activate|new"));
    }

    #[test]
    fn failed_restart_never_restarts_an_unverified_previous_release() {
        let (_dir, _bundle, operation, sink) = fixture();
        let remote = FakeRemote {
            fail_restart_version: Mutex::new(Some("new".into())),
            invalid_activate_version: Mutex::new(Some("old".into())),
            ..FakeRemote::default()
        };
        let error =
            activate_restart_with(&remote, &operation, "new", "old", 9990, sink).unwrap_err();
        assert!(error.message.contains("pre-upgrade backup"));
        assert_eq!(remote.calls().len(), 3);
    }

    #[test]
    fn server_update_failure_before_the_switch_leaves_the_host_alone() {
        let (_dir, _bundle, operation, sink) = fixture();
        let remote = server_remote("new", "old", Some("server_update"));

        let error =
            update_on_server_with(&remote, &operation, NEW_FROM_OLD, 9990, sink).unwrap_err();

        assert_eq!(error.code, "test_failure");
        assert_eq!(
            remote.calls(),
            ["run:server_update:sh|-s|--|new|9990", "run:probe:sh|-s"]
        );
    }

    #[test]
    fn server_update_version_mismatch_rolls_back() {
        let (_dir, _bundle, operation, sink) = fixture();
        let remote = server_remote("old", "new", None);

        let error =
            update_on_server_with(&remote, &operation, NEW_FROM_OLD, 9990, sink).unwrap_err();

        assert_eq!(error.code, "version_mismatch");
        assert!(remote
            .calls()
            .iter()
            .any(|call| call.starts_with("run:activate:sh|-s|--|old|")));
    }

    #[test]
    fn server_update_rejects_unsafe_versions_before_running_ssh() {
        let (_dir, _bundle, operation, sink) = fixture();
        let remote = server_remote("new", "new", None);
        for version in ["bad;touch /tmp/pwn", "$(id)", "-oProxyCommand=x", ".hidden"] {
            let switch = VersionSwitch {
                next: version,
                previous: "old",
            };
            assert!(
                update_on_server_with(&remote, &operation, switch, 9990, sink.clone()).is_err()
            );
            let switch = VersionSwitch {
                next: "new",
                previous: version,
            };
            assert!(
                update_on_server_with(&remote, &operation, switch, 9990, sink.clone()).is_err()
            );
        }
        assert!(remote.calls().is_empty());

        let probing = server_remote("new", "$(id)", None);
        assert!(probe_server_update_with(&probing, sink).is_err());
    }

    fn run_probe_script(home: &Path) -> String {
        use std::io::Write;
        let mut child = Command::new("sh")
            .arg("-s")
            .env("HOME", home)
            .stdin(std::process::Stdio::piped())
            .stdout(std::process::Stdio::piped())
            .spawn()
            .unwrap();
        child
            .stdin
            .take()
            .unwrap()
            .write_all(SERVER_UPDATE_PROBE_SCRIPT)
            .unwrap();
        let output = child.wait_with_output().unwrap();
        assert!(output.status.success());
        String::from_utf8(output.stdout).unwrap()
    }

    #[test]
    fn probe_script_reports_managed_version_and_cleanup_support() {
        use std::os::unix::fs::PermissionsExt;
        let home = tempfile::tempdir().unwrap();
        let bin = home.path().join(".local/bin");
        fs::create_dir_all(&bin).unwrap();
        assert_eq!(
            run_probe_script(home.path()),
            "{\"capable\":false,\"previous\":\"\"}\n"
        );

        for (version, help) in [("0.64.0", "--force"), ("0.83.0", "--force --cleanup")] {
            let release = home.path().join(".local/lib/tariboy").join(version);
            fs::create_dir_all(&release).unwrap();
            let cli = release.join("tariboy");
            fs::write(&cli, format!("#!/bin/sh\necho 'Usage: {help}'\n")).unwrap();
            fs::set_permissions(&cli, fs::Permissions::from_mode(0o755)).unwrap();
            let _ = fs::remove_file(bin.join("tariboy"));
            std::os::unix::fs::symlink(&cli, bin.join("tariboy")).unwrap();
            let capable = version == "0.83.0";
            assert_eq!(
                run_probe_script(home.path()),
                format!("{{\"capable\":{capable},\"previous\":\"{version}\"}}\n")
            );
        }
    }

    fn write_release(dir: &Path, version: &str, valid_checksums: bool) {
        fs::create_dir_all(dir).unwrap();
        for name in BINARIES {
            fs::write(dir.join(name), format!("{name}\n")).unwrap();
        }
        fs::write(dir.join("VERSION"), format!("{version}\n")).unwrap();
        let mut sums = String::new();
        for name in BINARIES {
            let output = Command::new("sha256sum")
                .arg(dir.join(name))
                .output()
                .unwrap();
            let hash = String::from_utf8(output.stdout)
                .unwrap()
                .split_whitespace()
                .next()
                .unwrap()
                .to_string();
            if valid_checksums {
                sums.push_str(&format!("{hash}  {name}\n"));
            } else {
                sums.push_str(&format!("00{hash}  {name}\n"));
            }
        }
        fs::write(dir.join("SHA256SUMS"), sums).unwrap();
    }

    #[test]
    fn installer_switches_links_only_after_valid_checksums() {
        let home = tempfile::tempdir().unwrap();
        let root = home.path().join(".local/lib/tariboy");
        let bin = home.path().join(".local/bin");
        fs::create_dir_all(&bin).unwrap();
        let old = root.join("old");
        write_release(&old, "old", true);
        for name in linked_binaries() {
            std::os::unix::fs::symlink(old.join(name), bin.join(name)).unwrap();
        }

        let bad = root.join(".stage-bad");
        write_release(&bad, "new", false);
        let failure = Command::new("sh")
            .arg(concat!(
                env!("CARGO_MANIFEST_DIR"),
                "/src/remote-install.sh"
            ))
            .args(["new", ".stage-bad"])
            .env("HOME", home.path())
            .status()
            .unwrap();
        assert!(!failure.success());
        for name in linked_binaries() {
            assert_eq!(fs::read_link(bin.join(name)).unwrap(), old.join(name));
        }
        assert!(!root.join("new").exists());

        let good = root.join(".stage-good");
        write_release(&good, "new", true);
        let success = Command::new("sh")
            .arg(concat!(
                env!("CARGO_MANIFEST_DIR"),
                "/src/remote-install.sh"
            ))
            .args(["new", ".stage-good"])
            .env("HOME", home.path())
            .status()
            .unwrap();
        assert!(success.success());
        for name in linked_binaries() {
            assert_eq!(
                fs::read_link(bin.join(name)).unwrap(),
                root.join("new").join(name)
            );
        }
        for module in [
            "tariboy-module-scripts",
            "tariboy-module-tasks",
            "tariboy-module-assessments",
            "tariboy-module-stores",
            "tariboy-module-compose",
            "tariboy-module-scheduler",
            "tariboy-module-groups",
        ] {
            assert!(root.join("new").join(module).is_file());
            assert!(fs::symlink_metadata(bin.join(module)).is_err());
        }
    }

    #[test]
    fn installer_switches_optional_store_binary_with_the_release() {
        let home = tempfile::tempdir().unwrap();
        let stage = home.path().join(".local/lib/tariboy/.stage-with-store");
        write_release(&stage, "new", true);
        fs::write(stage.join("tariboy-store"), b"tariboy-store\n").unwrap();
        let output = Command::new("sha256sum")
            .current_dir(&stage)
            .arg("tariboy-store")
            .output()
            .unwrap();
        let sums = stage.join("SHA256SUMS");
        let mut contents = fs::read(&sums).unwrap();
        contents.extend_from_slice(&output.stdout);
        fs::write(sums, contents).unwrap();

        let status = Command::new("sh")
            .arg(concat!(
                env!("CARGO_MANIFEST_DIR"),
                "/src/remote-install.sh"
            ))
            .args(["new", ".stage-with-store"])
            .env("HOME", home.path())
            .status()
            .unwrap();

        assert!(status.success());
        assert_eq!(
            fs::read_link(home.path().join(".local/bin/tariboy-store")).unwrap(),
            home.path().join(".local/lib/tariboy/new/tariboy-store")
        );
    }

    #[test]
    fn installer_removes_only_managed_legacy_tools_link() {
        let home = tempfile::tempdir().unwrap();
        let root = home.path().join(".local/lib/tariboy");
        let bin = home.path().join(".local/bin");
        let old = root.join("old");
        fs::create_dir_all(&bin).unwrap();
        write_release(&old, "old", true);
        fs::write(old.join("tariboy-tools"), b"old tools\n").unwrap();
        std::os::unix::fs::symlink(old.join("tariboy-tools"), bin.join("tariboy-tools")).unwrap();
        write_release(&root.join(".stage-new"), "new", true);

        let status = Command::new("sh")
            .arg(concat!(
                env!("CARGO_MANIFEST_DIR"),
                "/src/remote-install.sh"
            ))
            .args(["new", ".stage-new"])
            .env("HOME", home.path())
            .status()
            .unwrap();

        assert!(status.success());
        assert!(!fs::symlink_metadata(bin.join("tariboy-tools")).is_ok());

        let foreign = home.path().join("foreign-tools");
        fs::write(&foreign, b"foreign\n").unwrap();
        std::os::unix::fs::symlink(&foreign, bin.join("tariboy-tools")).unwrap();
        write_release(&root.join(".stage-next"), "next", true);
        let status = Command::new("sh")
            .arg(concat!(
                env!("CARGO_MANIFEST_DIR"),
                "/src/remote-install.sh"
            ))
            .args(["next", ".stage-next"])
            .env("HOME", home.path())
            .status()
            .unwrap();
        assert!(status.success());
        assert_eq!(fs::read_link(bin.join("tariboy-tools")).unwrap(), foreign);
    }

    #[test]
    fn installer_refuses_foreign_symlinks_without_replacing_any_link() {
        let home = tempfile::tempdir().unwrap();
        let root = home.path().join(".local/lib/tariboy");
        let bin = home.path().join(".local/bin");
        let foreign = home.path().join("foreign-package/bin");
        fs::create_dir_all(&bin).unwrap();
        fs::create_dir_all(&foreign).unwrap();
        let mut original = Vec::new();
        for name in linked_binaries() {
            let target = foreign.join(name);
            fs::write(&target, b"foreign\n").unwrap();
            std::os::unix::fs::symlink(&target, bin.join(name)).unwrap();
            original.push(target);
        }
        write_release(&root.join(".stage-new"), "new", true);

        let output = Command::new("sh")
            .arg(concat!(
                env!("CARGO_MANIFEST_DIR"),
                "/src/remote-install.sh"
            ))
            .args(["new", ".stage-new"])
            .env("HOME", home.path())
            .output()
            .unwrap();

        assert!(!output.status.success());
        assert!(
            String::from_utf8_lossy(&output.stderr).contains("foreign symlink"),
            "{}",
            String::from_utf8_lossy(&output.stderr)
        );
        for (name, target) in linked_binaries().iter().zip(original) {
            assert_eq!(fs::read_link(bin.join(name)).unwrap(), target);
        }
        assert!(!root.join("new").exists());
    }

    #[test]
    fn stage_mode_publishes_release_without_switching_links_then_activate_switches() {
        let home = tempfile::tempdir().unwrap();
        let root = home.path().join(".local/lib/tariboy");
        let bin = home.path().join(".local/bin");
        let old = root.join("old");
        write_release(&old, "old", true);
        fs::create_dir_all(&bin).unwrap();
        for name in linked_binaries() {
            std::os::unix::fs::symlink(old.join(name), bin.join(name)).unwrap();
        }
        std::os::unix::fs::symlink(old.join("tariboy-tasks"), bin.join("ttasks")).unwrap();
        std::os::unix::fs::symlink(old.join("tariboy-mail"), bin.join("tmail")).unwrap();
        std::os::unix::fs::symlink(old.join("tariboy-scripts"), bin.join("tscripts")).unwrap();
        write_release(&root.join(".stage-update"), "update", true);
        let script = concat!(env!("CARGO_MANIFEST_DIR"), "/src/remote-install.sh");

        let staged = Command::new("sh")
            .arg(script)
            .args(["update", ".stage-update", "stage"])
            .env("HOME", home.path())
            .output()
            .unwrap();
        assert!(staged.status.success());
        let staged_release: StagedRelease = serde_json::from_slice(&staged.stdout).unwrap();
        assert_eq!(staged_release.version, "update");
        assert_eq!(staged_release.previous, "old");
        assert!(root.join("update").is_dir());
        assert_eq!(
            fs::read_link(bin.join("ttasks")).unwrap(),
            old.join("tariboy-tasks")
        );
        assert_eq!(
            fs::read_link(bin.join("tmail")).unwrap(),
            old.join("tariboy-mail")
        );
        assert_eq!(
            fs::read_link(bin.join("tscripts")).unwrap(),
            old.join("tariboy-scripts")
        );
        assert_eq!(
            fs::read_link(bin.join("tariboy")).unwrap(),
            old.join("tariboy")
        );

        let activated = Command::new("sh")
            .arg(script)
            .args(["update", ".stage-activate", "activate", "old"])
            .env("HOME", home.path())
            .output()
            .unwrap();
        assert!(activated.status.success());
        let activation: Activation = serde_json::from_slice(&activated.stdout).unwrap();
        assert_eq!(activation.version, "update");
        assert_eq!(activation.previous, "old");
        assert_eq!(
            fs::read_link(bin.join("ttasks")).unwrap(),
            root.join("update/tariboy-tasks")
        );
        assert_eq!(
            fs::read_link(bin.join("tmail")).unwrap(),
            root.join("update/tariboy-mail")
        );
        assert_eq!(
            fs::read_link(bin.join("tscripts")).unwrap(),
            root.join("update/tariboy-scripts")
        );
        for name in linked_binaries() {
            assert_eq!(
                fs::read_link(home.path().join(".local/bin").join(name)).unwrap(),
                root.join("update").join(name)
            );
        }
    }

    #[test]
    fn activate_compare_and_swap_does_not_clobber_a_concurrent_release() {
        let home = tempfile::tempdir().unwrap();
        let root = home.path().join(".local/lib/tariboy");
        let bin = home.path().join(".local/bin");
        fs::create_dir_all(&bin).unwrap();
        for version in ["old", "update", "concurrent"] {
            use std::os::unix::fs::PermissionsExt;
            let release = root.join(version);
            write_release(&release, version, true);
            for name in BINARIES {
                fs::set_permissions(release.join(name), fs::Permissions::from_mode(0o755)).unwrap();
            }
        }
        for name in linked_binaries() {
            std::os::unix::fs::symlink(root.join("old").join(name), bin.join(name)).unwrap();
        }
        for name in linked_binaries() {
            fs::remove_file(bin.join(name)).unwrap();
            std::os::unix::fs::symlink(root.join("concurrent").join(name), bin.join(name)).unwrap();
        }

        let output = Command::new("sh")
            .arg(concat!(
                env!("CARGO_MANIFEST_DIR"),
                "/src/remote-install.sh"
            ))
            .args(["update", ".stage-cas", "activate", "old"])
            .env("HOME", home.path())
            .output()
            .unwrap();

        assert!(!output.status.success());
        assert!(String::from_utf8_lossy(&output.stderr).contains("release conflict"));
        for name in linked_binaries() {
            assert_eq!(
                fs::read_link(bin.join(name)).unwrap(),
                root.join("concurrent").join(name)
            );
        }
    }

    #[test]
    fn installer_rejects_path_like_staging_names() {
        let home = tempfile::tempdir().unwrap();
        for staging in [".stage-a/../escape", "../stage", ".stage-", ".stage-a_b"] {
            let status = Command::new("sh")
                .arg(concat!(
                    env!("CARGO_MANIFEST_DIR"),
                    "/src/remote-install.sh"
                ))
                .args(["1.0.0", staging])
                .env("HOME", home.path())
                .status()
                .unwrap();
            assert!(!status.success(), "accepted {staging}");
        }
    }

    #[test]
    fn installer_rolls_back_every_link_when_a_mid_switch_move_fails() {
        let home = tempfile::tempdir().unwrap();
        let root = home.path().join(".local/lib/tariboy");
        let bin = home.path().join(".local/bin");
        fs::create_dir_all(&bin).unwrap();
        let old = root.join("old");
        write_release(&old, "old", true);
        for name in linked_binaries() {
            std::os::unix::fs::symlink(old.join(name), bin.join(name)).unwrap();
        }
        std::os::unix::fs::symlink(old.join("tariboy-tasks"), bin.join("ttasks")).unwrap();
        std::os::unix::fs::symlink(old.join("tariboy-mail"), bin.join("tmail")).unwrap();
        std::os::unix::fs::symlink(old.join("tariboy-scripts"), bin.join("tscripts")).unwrap();
        write_release(&root.join(".stage-new"), "new", true);

        let tools = tempfile::tempdir().unwrap();
        let counter = tools.path().join("mv-count");
        // Move 18 backs up the shim, after both Tasks, both mail and both
        // scripts links have switched.
        crate::testbin::executable(
            tools.path(),
            "mv",
            r#"count=0
if test -f "$MV_TEST_COUNTER"; then count=$(cat "$MV_TEST_COUNTER"); fi
count=$((count + 1))
printf '%s' "$count" > "$MV_TEST_COUNTER"
if test "$count" -eq 18; then exit 70; fi
exec /bin/mv "$@""#,
        );
        let path = format!(
            "{}:{}",
            tools.path().display(),
            std::env::var("PATH").unwrap_or_default()
        );
        let status = Command::new("sh")
            .arg(concat!(
                env!("CARGO_MANIFEST_DIR"),
                "/src/remote-install.sh"
            ))
            .args(["new", ".stage-new"])
            .env("HOME", home.path())
            .env("PATH", path)
            .env("MV_TEST_COUNTER", &counter)
            .status()
            .unwrap();

        assert!(!status.success());
        assert!(
            fs::read_to_string(&counter)
                .unwrap()
                .trim()
                .parse::<u32>()
                .unwrap()
                >= 18
        );
        for name in linked_binaries() {
            assert_eq!(fs::read_link(bin.join(name)).unwrap(), old.join(name));
        }
        assert!(!root.join("new").exists());
        assert_eq!(
            fs::read_link(bin.join("ttasks")).unwrap(),
            old.join("tariboy-tasks")
        );
        assert_eq!(
            fs::read_link(bin.join("tmail")).unwrap(),
            old.join("tariboy-mail")
        );
    }

    #[test]
    fn concurrent_installers_publish_one_complete_link_set() {
        let home = tempfile::tempdir().unwrap();
        let root = home.path().join(".local/lib/tariboy");
        write_release(&root.join(".stage-one"), "one", true);
        write_release(&root.join(".stage-two"), "two", true);

        let tools = tempfile::tempdir().unwrap();
        crate::testbin::executable(
            tools.path(),
            "mv",
            r#"sleep 0.02
exec /bin/mv "$@""#,
        );
        let path = format!(
            "{}:{}",
            tools.path().display(),
            std::env::var("PATH").unwrap_or_default()
        );
        let script = concat!(env!("CARGO_MANIFEST_DIR"), "/src/remote-install.sh");
        let mut first = Command::new("sh")
            .arg(script)
            .args(["one", ".stage-one"])
            .env("HOME", home.path())
            .env("PATH", &path)
            .stdout(std::process::Stdio::null())
            .spawn()
            .unwrap();
        let mut second = Command::new("sh")
            .arg(script)
            .args(["two", ".stage-two"])
            .env("HOME", home.path())
            .env("PATH", &path)
            .stdout(std::process::Stdio::null())
            .spawn()
            .unwrap();
        assert!(first.wait().unwrap().success());
        assert!(second.wait().unwrap().success());

        let bin = home.path().join(".local/bin");
        let targets = linked_binaries()
            .iter()
            .map(|name| fs::read_link(bin.join(name)).unwrap())
            .collect::<Vec<_>>();
        let release = targets[0].parent().unwrap().to_path_buf();
        assert!(
            release == root.join("one") || release == root.join("two"),
            "unexpected release {}",
            release.display()
        );
        for (name, target) in linked_binaries().iter().zip(targets) {
            assert_eq!(target, release.join(name));
        }
        assert!(root.join(".install.lock").is_file());
    }

    /// macos_like_path exposes every system tool except the two macOS lacks:
    /// util-linux `flock` and coreutils `sha256sum`.
    fn macos_like_path(dir: &Path) -> String {
        path_without(dir, &["flock", "sha256sum"])
    }

    /// path_without exposes every system tool except `hidden` through `dir`.
    fn path_without(dir: &Path, hidden: &[&str]) -> String {
        for system in ["/usr/bin", "/bin"] {
            for entry in fs::read_dir(system).unwrap().flatten() {
                let name = entry.file_name();
                if hidden.iter().any(|hidden| name == *hidden) {
                    continue;
                }
                let link = dir.join(&name);
                if !link.exists() {
                    let _ = std::os::unix::fs::symlink(entry.path(), link);
                }
            }
        }
        dir.display().to_string()
    }

    #[test]
    fn installer_works_without_flock_and_sha256sum() {
        let home = tempfile::tempdir().unwrap();
        let root = home.path().join(".local/lib/tariboy");
        write_release(&root.join(".stage-bad"), "bad", false);
        write_release(&root.join(".stage-one"), "one", true);
        write_release(&root.join(".stage-two"), "two", true);
        let tools = tempfile::tempdir().unwrap();
        crate::testbin::executable(
            tools.path(),
            "mv",
            r#"sleep 0.02
exec /bin/mv "$@""#,
        );
        let path = macos_like_path(tools.path());
        let script = concat!(env!("CARGO_MANIFEST_DIR"), "/src/remote-install.sh");
        let run = |version: &str, stage: &str| {
            Command::new("/bin/sh")
                .arg(script)
                .args([version, stage])
                .env("HOME", home.path())
                .env("PATH", &path)
                .stdout(std::process::Stdio::null())
                .spawn()
                .unwrap()
        };

        assert!(!run("bad", ".stage-bad").wait().unwrap().success());
        assert!(!root.join("bad").exists());

        let mut first = run("one", ".stage-one");
        let mut second = run("two", ".stage-two");
        assert!(first.wait().unwrap().success());
        assert!(second.wait().unwrap().success());
        let bin = home.path().join(".local/bin");
        let targets = linked_binaries()
            .iter()
            .map(|name| fs::read_link(bin.join(name)).unwrap())
            .collect::<Vec<_>>();
        let release = targets[0].parent().unwrap().to_path_buf();
        assert!(release == root.join("one") || release == root.join("two"));
        for (name, target) in linked_binaries().iter().zip(targets) {
            assert_eq!(target, release.join(name));
        }
    }

    #[test]
    fn python_lock_fallback_reports_a_held_lock() {
        let home = tempfile::tempdir().unwrap();
        let root = home.path().join(".local/lib/tariboy");
        fs::create_dir_all(&root).unwrap();
        write_release(&root.join(".stage-next"), "next", true);
        let lock = root.join(".install.lock");
        let ready = home.path().join("lock-ready");
        let mut owner = Command::new("sh")
            .args([
                "-c",
                "exec 9>\"$1\"; flock 9; : >\"$2\"; exec sleep 30",
                "lock-owner",
            ])
            .arg(&lock)
            .arg(&ready)
            .spawn()
            .unwrap();
        let deadline = std::time::Instant::now() + Duration::from_secs(2);
        while !ready.exists() && std::time::Instant::now() < deadline {
            std::thread::sleep(Duration::from_millis(10));
        }
        assert!(ready.exists(), "lock owner never became ready");
        let tools = tempfile::tempdir().unwrap();
        let status = Command::new("/bin/sh")
            .arg(concat!(
                env!("CARGO_MANIFEST_DIR"),
                "/src/remote-install.sh"
            ))
            .args(["next", ".stage-next"])
            .env("HOME", home.path())
            .env("PATH", macos_like_path(tools.path()))
            .env("TARIBOY_INSTALL_LOCK_WAIT", "1")
            .status()
            .unwrap();
        owner.kill().unwrap();
        owner.wait().unwrap();
        assert_eq!(status.code(), Some(75));
        assert!(!root.join("next").exists());
    }

    #[test]
    fn killed_lock_owner_does_not_block_the_next_install() {
        let home = tempfile::tempdir().unwrap();
        let root = home.path().join(".local/lib/tariboy");
        fs::create_dir_all(&root).unwrap();
        write_release(&root.join(".stage-next"), "next", true);
        let lock = root.join(".install.lock");
        let ready = home.path().join("lock-ready");
        let mut owner = Command::new("sh")
            .args([
                "-c",
                "exec 9>\"$1\"; flock 9; : >\"$2\"; exec sleep 30",
                "lock-owner",
            ])
            .arg(&lock)
            .arg(&ready)
            .spawn()
            .unwrap();
        let deadline = std::time::Instant::now() + Duration::from_secs(2);
        while !ready.exists() && std::time::Instant::now() < deadline {
            std::thread::sleep(Duration::from_millis(10));
        }
        assert!(ready.exists(), "lock owner never became ready");
        owner.kill().unwrap();
        owner.wait().unwrap();

        let status = Command::new("sh")
            .arg(concat!(
                env!("CARGO_MANIFEST_DIR"),
                "/src/remote-install.sh"
            ))
            .args(["next", ".stage-next"])
            .env("HOME", home.path())
            .status()
            .unwrap();
        assert!(status.success());
        for name in linked_binaries() {
            assert_eq!(
                fs::read_link(home.path().join(".local/bin").join(name)).unwrap(),
                root.join("next").join(name)
            );
        }
    }

    const DOWNLOAD_VERSION: &str = "1.2.3";
    const DOWNLOAD_ARCHIVE: &str = "tariboy_1.2.3_linux-x86_64.tar.gz";

    /// serve_releases answers GET requests with files under `root` and 404
    /// otherwise, like a GitHub releases mirror on 127.0.0.1.
    fn serve_releases(root: &Path) -> String {
        use std::io::{BufRead, BufReader, Write};
        let listener = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
        let address = listener.local_addr().unwrap();
        let root = root.to_path_buf();
        std::thread::spawn(move || {
            for stream in listener.incoming().flatten() {
                let mut reader = BufReader::new(stream.try_clone().unwrap());
                let mut request = String::new();
                if reader.read_line(&mut request).is_err() {
                    continue;
                }
                loop {
                    let mut header = String::new();
                    if reader.read_line(&mut header).unwrap_or(0) == 0 || header == "\r\n" {
                        break;
                    }
                }
                let path = request.split_whitespace().nth(1).unwrap_or("/");
                let mut stream = stream;
                match fs::read(root.join(path.trim_start_matches('/'))) {
                    Ok(body) => {
                        let _ = write!(
                            stream,
                            "HTTP/1.1 200 OK\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
                            body.len()
                        );
                        let _ = stream.write_all(&body);
                    }
                    Err(_) => {
                        let _ = stream.write_all(
                            b"HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\nConnection: close\r\n\r\n",
                        );
                    }
                }
            }
        });
        format!("http://{address}")
    }

    fn sha256(path: &Path) -> String {
        let output = Command::new("sha256sum").arg(path).output().unwrap();
        String::from_utf8(output.stdout)
            .unwrap()
            .split_whitespace()
            .next()
            .unwrap()
            .to_string()
    }

    /// publish_release writes a server archive and the release SHA256SUMS
    /// under `root/download/v<version>/`. `entries` overrides the archive
    /// member names; `sums` overrides the release checksum file.
    fn publish_release(root: &Path, entries: Option<&[&str]>, sums: Option<&str>) {
        let payload = tempfile::tempdir().unwrap();
        write_release(payload.path(), DOWNLOAD_VERSION, true);
        fs::copy(
            concat!(env!("CARGO_MANIFEST_DIR"), "/src/remote-install.sh"),
            payload.path().join("remote-install.sh"),
        )
        .unwrap();
        let release = root.join(format!("download/v{DOWNLOAD_VERSION}"));
        fs::create_dir_all(&release).unwrap();
        let archive = release.join(DOWNLOAD_ARCHIVE);
        let mut names = BINARIES.to_vec();
        names.extend(["VERSION", "SHA256SUMS", "remote-install.sh"]);
        let renamed = entries.unwrap_or(&names);
        // python3 tarfile writes member names tar itself would sanitize.
        let script = r#"import sys, tarfile
src, out = sys.argv[1], sys.argv[2]
names = sys.argv[3].split(",")
renamed = sys.argv[4].split(",")
with tarfile.open(out, "w:gz") as archive:
    for index, name in enumerate(names):
        archive.add(src + "/" + name, arcname=renamed[index] if index < len(renamed) else name)
"#;
        let status = Command::new("python3")
            .args(["-c", script])
            .arg(payload.path())
            .arg(&archive)
            .arg(names.join(","))
            .arg(renamed.join(","))
            .status()
            .unwrap();
        assert!(status.success());
        let sums = sums
            .map(str::to_string)
            .unwrap_or_else(|| format!("{}  {DOWNLOAD_ARCHIVE}\n", sha256(&archive)));
        fs::write(release.join("SHA256SUMS"), sums).unwrap();
    }

    fn download_home() -> (tempfile::TempDir, std::path::PathBuf) {
        let home = tempfile::tempdir().unwrap();
        let stage = home.path().join(".local/lib/tariboy/.stage-dl");
        fs::create_dir_all(&stage).unwrap();
        (home, stage)
    }

    fn run_download(
        home: &Path,
        archive: &str,
        base_url: &str,
        path: Option<&str>,
    ) -> std::process::Output {
        let mut command = Command::new("/bin/sh");
        command
            .arg(concat!(
                env!("CARGO_MANIFEST_DIR"),
                "/src/remote-download.sh"
            ))
            .args([DOWNLOAD_VERSION, ".stage-dl", archive, base_url])
            .env("HOME", home);
        if let Some(path) = path {
            command.env("PATH", path);
        }
        command.output().unwrap()
    }

    fn stderr(output: &std::process::Output) -> String {
        String::from_utf8_lossy(&output.stderr).into_owned()
    }

    fn stage_entries(stage: &Path) -> Vec<String> {
        let mut entries = fs::read_dir(stage)
            .unwrap()
            .map(|entry| entry.unwrap().file_name().to_string_lossy().into_owned())
            .collect::<Vec<_>>();
        entries.sort();
        entries
    }

    #[test]
    fn download_stages_a_verified_archive_the_installer_accepts() {
        let releases = tempfile::tempdir().unwrap();
        publish_release(releases.path(), None, None);
        let base_url = serve_releases(releases.path());
        for hidden in [&[][..], &["curl"][..], &["sha256sum"][..]] {
            let (home, stage) = download_home();
            let tools = tempfile::tempdir().unwrap();
            let path = path_without(tools.path(), hidden);
            let output = run_download(home.path(), DOWNLOAD_ARCHIVE, &base_url, Some(&path));
            assert!(output.status.success(), "{hidden:?}: {}", stderr(&output));
            let mut expected = BINARIES
                .iter()
                .map(|name| name.to_string())
                .collect::<Vec<_>>();
            expected.extend(["SHA256SUMS", "VERSION", "remote-install.sh"].map(String::from));
            expected.sort();
            assert_eq!(stage_entries(&stage), expected, "{hidden:?}");

            let install = Command::new("sh")
                .arg(concat!(
                    env!("CARGO_MANIFEST_DIR"),
                    "/src/remote-install.sh"
                ))
                .args([DOWNLOAD_VERSION, ".stage-dl"])
                .env("HOME", home.path())
                .output()
                .unwrap();
            assert!(install.status.success(), "{}", stderr(&install));
            let release = home
                .path()
                .join(".local/lib/tariboy")
                .join(DOWNLOAD_VERSION);
            for name in linked_binaries() {
                assert_eq!(
                    fs::read_link(home.path().join(".local/bin").join(name)).unwrap(),
                    release.join(name)
                );
            }
        }
    }

    #[test]
    fn download_rejects_a_checksum_mismatch_or_a_missing_checksum() {
        for (sums, message) in [
            (
                format!("{}  {DOWNLOAD_ARCHIVE}\n", "0".repeat(64)),
                "checksum mismatch",
            ),
            (format!("{}  other.tar.gz\n", "0".repeat(64)), "no checksum"),
        ] {
            let releases = tempfile::tempdir().unwrap();
            publish_release(releases.path(), None, Some(&sums));
            let base_url = serve_releases(releases.path());
            let (home, stage) = download_home();
            let output = run_download(home.path(), DOWNLOAD_ARCHIVE, &base_url, None);
            assert!(!output.status.success());
            assert!(stderr(&output).contains(message), "{}", stderr(&output));
            assert!(stage_entries(&stage).iter().all(|name| name == ".download"));
        }
    }

    #[test]
    fn download_names_the_url_of_an_unpublished_release() {
        let releases = tempfile::tempdir().unwrap();
        let base_url = serve_releases(releases.path());
        let (home, _stage) = download_home();
        let output = run_download(home.path(), DOWNLOAD_ARCHIVE, &base_url, None);
        assert!(!output.status.success());
        let message = stderr(&output);
        assert!(
            message.contains(&format!(
                "{base_url}/download/v{DOWNLOAD_VERSION}/SHA256SUMS"
            )),
            "{message}"
        );
    }

    #[test]
    fn download_rejects_archive_entries_outside_the_stage_root() {
        let mut names = BINARIES.to_vec();
        names.extend(["VERSION", "SHA256SUMS", "remote-install.sh"]);
        for unsafe_name in ["nested/tariboyd", "../tariboyd", "..", ".hidden"] {
            let mut entries = names.clone();
            entries[0] = unsafe_name;
            let releases = tempfile::tempdir().unwrap();
            publish_release(releases.path(), Some(&entries), None);
            let base_url = serve_releases(releases.path());
            let (home, stage) = download_home();
            let output = run_download(home.path(), DOWNLOAD_ARCHIVE, &base_url, None);
            assert!(!output.status.success(), "{unsafe_name}");
            assert!(
                stderr(&output).contains("unsafe archive entry"),
                "{unsafe_name}: {}",
                stderr(&output)
            );
            assert!(!stage.join("tariboy").exists(), "{unsafe_name}");
            assert!(!home.path().join(".local/lib/tariboy/tariboyd").exists());
        }
    }

    #[test]
    fn download_requires_curl_or_wget() {
        let (home, _stage) = download_home();
        let tools = tempfile::tempdir().unwrap();
        let path = path_without(tools.path(), &["curl", "wget"]);
        let output = run_download(
            home.path(),
            DOWNLOAD_ARCHIVE,
            "https://example.com",
            Some(&path),
        );
        assert!(!output.status.success());
        assert!(
            stderr(&output).contains("curl or wget"),
            "{}",
            stderr(&output)
        );
    }

    #[test]
    fn download_rejects_invalid_arguments_before_any_request() {
        let (home, _stage) = download_home();
        for (archive, base_url) in [
            (DOWNLOAD_ARCHIVE, "http://example.com/releases"),
            (DOWNLOAD_ARCHIVE, "ftp://example.com"),
            (DOWNLOAD_ARCHIVE, "https://example.com/$(id)"),
            (DOWNLOAD_ARCHIVE, "https://example.com/a b"),
            (DOWNLOAD_ARCHIVE, ""),
            ("tariboy_9.9.9_linux-x86_64.tar.gz", "https://example.com"),
            ("tariboy_1.2.3_windows-x86_64.tar.gz", "https://example.com"),
            (
                "../tariboy_1.2.3_linux-x86_64.tar.gz",
                "https://example.com",
            ),
        ] {
            let output = run_download(home.path(), archive, base_url, Some(""));
            assert_eq!(output.status.code(), Some(64), "{archive} {base_url}");
        }
    }
}
