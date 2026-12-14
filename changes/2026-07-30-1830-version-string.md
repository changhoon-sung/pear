# Local version checks

`VERSION` supplies the version string for both executables. After changing it,
run `make version-sync` and commit the generated Swift and Go constants.
`make check-version` checks for drift without writing files.

Use `pear --version` and `pear-daemon --version` to verify a local installation.
