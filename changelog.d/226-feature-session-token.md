The provider accepts an optional sensitive `session_token` attribute, or
`RUSTFS_SESSION_TOKEN` in the environment, for temporary RustFS STS credentials
such as those returned by `AssumeRole` or `AssumeRoleWithWebIdentity`. The token
is passed to both the S3 client and the admin API client; static `access_key`
and `secret_key` behaviour is unchanged when it is unset.
