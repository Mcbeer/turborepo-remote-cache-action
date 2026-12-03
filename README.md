# turborepo-remote-cache-server

A small Turborepo remote cache server (API v8) backed by S3. It runs as a step in a
GitHub Actions job and exports `TURBO_API`, `TURBO_TOKEN` and `TURBO_TEAM` for later steps.

## Usage

```yaml
permissions:
  id-token: write
  contents: read

steps:
  - uses: actions/checkout@v4
  - uses: aws-actions/configure-aws-credentials@v4
    with:
      role-to-assume: arn:aws:iam::123456789012:role/turbo-cache
      aws-region: eu-west-1
  - uses: <owner>/turborepo-remote-cache-server@v1.0.0
    with:
      bucket: my-turbo-cache
      prefix: my-repo        # optional
      # team: defaults to the repository owner
      # port: defaults to 41230
      # token: random when empty
  - run: npx turbo run build
```

Use a full release tag as the action ref. The action downloads the release binary for
that tag. AWS credentials come only from the default AWS credential chain (env vars from
`configure-aws-credentials`, web identity, instance role). The action has no key inputs.

## IAM permissions

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": ["s3:GetObject", "s3:PutObject"],
      "Resource": "arn:aws:s3:::my-turbo-cache/*"
    },
    {
      "Effect": "Allow",
      "Action": "s3:ListBucket",
      "Resource": "arn:aws:s3:::my-turbo-cache"
    }
  ]
}
```

`s3:ListBucket` is required. Without it, S3 returns 403 for a missing object, and the
server reports the miss as an access error (500), not a cache miss (404).

## Turborepo settings

The server does not support CORS preflight (`OPTIONS`). Keep Turborepo `preflight`
off (the default; do not set `--preflight` or `TURBO_PREFLIGHT`).

## Server configuration

| Env           | Meaning                                |
|---------------|----------------------------------------|
| `CACHE_BUCKET`| S3 bucket (required)                   |
| `CACHE_PREFIX`| Optional key prefix                    |
| `TURBO_TOKEN` | Bearer token (required)                |
| `LISTEN_ADDR` | Listen address, default `127.0.0.1:8080` |

Objects are stored at `<prefix>/<team>/<hash>`. Health check: `GET /health`.

## Release

Push a `v*` tag. The release workflow builds `turbo-cache-server-<os>-<arch>[.exe]` for
linux, darwin and windows on amd64 and arm64, and attaches them to the GitHub release.
