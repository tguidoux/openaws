# Security Policy

## Supported Versions

openaws is in active development. Security updates are applied to the latest
release and the `main` branch.

| Version | Supported          |
|---------|--------------------|
| latest  | ✅ Security fixes  |
| < latest | ❌ Not supported  |

## Reporting a Vulnerability

We take security vulnerabilities seriously. If you discover a security issue,
please report it responsibly.

### How to Report

**Do NOT open a public GitHub issue for security vulnerabilities.**

Instead, please report vulnerabilities via one of these channels:

1. **GitHub Security Advisories** (preferred):
   - Go to the [Security tab](https://github.com/tguidoux/openaws/security/advisories/new)
   - Click "Report a vulnerability"
   - Fill in the details

2. **Email**: Send details to the repository owner via GitHub
   (open a private security advisory first, then share further details as needed)

### What to Include

Please include as much of the following as possible:

- Description of the vulnerability and its impact
- Steps to reproduce the issue
- Affected versions (if known)
- Proof of concept (if available)
- Suggested fix (if any)

### Response Timeline

| Step | Target |
|------|--------|
| Acknowledgment of report | Within 48 hours |
| Initial assessment | Within 5 business days |
| Fix or mitigation | Within 30 days (severity-dependent) |
| Public disclosure | After a fix is released, coordinated with reporter |

### What to Expect

- We will acknowledge your report promptly.
- We will investigate and validate the issue.
- We will work on a fix and coordinate disclosure with you.
- We will credit you in the security advisory (unless you prefer to remain anonymous).

## Security Best Practices for Deployments

When deploying openaws in production:

- **Change the default server secret** — The `serverSecret` in `config.yaml` must
  be changed from the default value. Use AWS SSM Parameter Store or a secrets
  manager for production.
- **Enable TLS** — Configure TLS termination at the load balancer or use the
  built-in TLS support.
- **Restrict network access** — Use Kubernetes NetworkPolicies or firewall rules
  to limit access to trusted clients only. The Helm charts enable a NetworkPolicy
  by default that only lets the openaws console reach the web UI port.
- **Keep the web UIs private** — Every service UI requires a sign-in, but it gives
  full access to the service's data (decrypted SecureStrings, message bodies,
  objects, root access keys on OpenIAM). Reach the UIs through the console
  (`console.login: true`) instead of publishing their ports, set `ui.allowedHosts`
  to the names you use, and set `ui.enabled: false` on services whose UI you do
  not need. Releases before the UI sign-in served the UIs without authentication.
- **Use distroless images** — The provided container images are distroless for
  minimal attack surface.
- **Run as non-root** — The container images run as a non-root user by default.
- **Keep dependencies updated** — We use Dependabot to monitor dependency
  vulnerabilities. Review and merge dependency updates promptly.

## If a web UI was exposed

Releases before the UI sign-in (see `CHANGELOG.md`, "Security") served every service
UI without authentication and bypassed OpenIAM. If a UI port of such a release was
reachable by anyone you do not fully trust (published port, LAN, VPN, another pod
or container, a reverse-proxy name):

1. **Close the exposure first.** Remove the reverse-proxy names and published
   ports of the UIs (or set `ui.enabled: false`), then upgrade.
2. **Treat every secret the UI could show as leaked, and rotate it at its source.**
   SSM: every parameter, especially `SecureString`s (third-party API keys,
   database passwords, signing keys); store the new value with `aws ssm
   put-parameter --overwrite`. S3: secrets stored in objects. SQS: credentials or
   tokens carried in message bodies. OpenFlags: SDK keys.
3. **Audit and rotate access keys.** List the keys of OpenIAM and of each service,
   delete the ones you do not recognise, and rotate the others:

   ```bash
   export OPENAWS_TOKEN=...                               # openaws.token
   openaws credentials list --endpoint http://iam:9380    # root access keys (OpenIAM)
   openaws credentials list --endpoint http://sqs:9324    # repeat for every service
   openaws credentials delete --endpoint http://iam:9380 <ID>
   ```

4. **Audit OpenIAM.** Look for users, access keys, roles (trust policies naming
   unknown principals), policies and permissions boundaries you did not create:

   ```bash
   aws iam list-users; aws iam list-roles; aws iam list-policies --scope Local
   aws iam list-access-keys --user-name <user>
   aws iam list-attached-user-policies --user-name <user>
   aws iam get-role --role-name <role>                     # AssumeRolePolicyDocument
   ```

5. **Check for tampering.** Compare SSM parameters (values and
   `LastModifiedDate`), OpenFlags configurations, bucket policies and versioning,
   and queue attributes with what your applications expect.
6. **Read the logs.** From the UI sign-in release on, UI sign-ins, failures,
   credential changes and SecureString reveals are logged with the principal and
   client address (search for `UI sign-in`, `from the UI by`, `on the UI by`).

## Disclosure Policy

- We follow coordinated disclosure.
- Vulnerabilities are disclosed after a fix is available.
- We request a 90-day window to fix issues before public disclosure, but this
  is flexible based on severity and reporter preference.
