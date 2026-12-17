# AMP 3 native control integration — development

## Current status

The HTTP transport and unit tests are an initial foundation only. No game
lifecycle action has been enabled, and AMP 2 control paths are unchanged.
Do not reuse AMP 2 API routes, credentials, or process-control commands
without verifying the AMP 3 contract.

CubeCoders introduced the installed API browser in AMP 3.0.1 and service
accounts/access tokens in AMP 3.0.5:

- https://discourse.cubecoders.com/t/amp-3-beta-neptune-v3-0-1-release-notes/43679
- https://discourse.cubecoders.com/t/amp-3-beta-neptune-v3-0-5-release-notes/43880

## Required contract from an AMP 3 installation

1. Sign into AMP 3 as the administrator. Enable the API browser in Settings,
   Development, and open the reference.
2. Export the API description if the browser provides a download, or capture
   the documentation for token authentication, listing/getting a shard,
   shard start/stop/restart/update, and operation/task status. Later collect
   snapshots and application settings.
3. Preserve method, route, parameter names/types, response schema/status
   codes, and required permission names. Redact private IPs, real tokens,
   session cookies, credentials, and real account or shard IDs. Do not share
   raw authenticated browser HAR captures.
4. Create a dedicated service account in Access. For initial qualification,
   grant only the permissions needed for the documented read-only
   shard/status methods, scoped to the Dune shard if supported. Create a
   short-lived access token locally; never put it in Git, screenshots,
   command-line arguments, or chat. Increase permissions only when testing
   an explicitly approved operation.
5. Determine whether the controller is reachable from the dashboard's
   network namespace. Prefer a trusted HTTPS origin. Do not disable TLS
   certificate checks; do not expose AMP publicly just to connect Dune Admin.

## Implementation stages

- Contract capture and typed read-only shard/status adapter.
- Local credential configuration, precise shard identity and endpoint
  validation, health/status discovery. Credentials stay on the host.
- Owner/permission-gated lifecycle actions with explicit operation states;
  AMP remains the orchestrator. No Podman restarts or process-kill fallback.
- Maintain Dune Admin reachability when the shard namespace disappears or
  changes. Qualify stopped-shard start and restart before enabling them:
  the existing dashboard/proxy reside in the game namespace and require a
  usable database on startup, so lifecycle control needs a control-plane
  path independent of that namespace.
- Settings and snapshots through separately verified, scoped API calls.

For writes, distinguish request accepted from operation completed; poll
the documented status endpoint. Never blindly retry a mutation after a
timeout, and never report success merely because an HTTP request returned
200. Do not enable actions until tested with scoped credentials against
the target installation. Keep stable main unchanged until qualified.

## Tests

Transport tests use local fixtures only, covering trusted TLS, origin
validation, credential forwarding within the fixed origin, redirect
rejection, response limits, errors without upstream body disclosure, and
invalid route rejection. They do not validate an actual AMP endpoint.
