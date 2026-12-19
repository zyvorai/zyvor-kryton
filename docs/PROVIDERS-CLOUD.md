---
hero:
  eyebrow: CLOUD PROVIDERS
  title: AWS, GCP and Azure providers
---

The cloud provider family runs **one Kryton machine as one cloud VM** on AWS, GCP or Azure. It talks to each cloud's REST API directly (no cloud SDKs), so Kryton keeps its two direct Go dependencies.

> **Proof level: fake servers only.** Everything here is tested against `httptest` fakes of the EC2 Query, Compute Engine and Azure Resource Manager APIs. **It has never run against a real cloud account.** Treat the first real run as a first test: use a throwaway account or resource group, a budget alert, and `reaper.dryRun: true` until the logged actions look right. IAM sketches below are **unreviewed examples**. Items marked **[verify]** depend on vendor names and behaviour we could not check without an account.

Design background: the merged cloud design in `zyvorai/zyvor-fluxvm` (`docs/cloud/products/kryton.md`, `provisioning.md`, `security-and-cost.md`).

## What you get

| | AWS | GCP | Azure |
|---|---|---|---|
| `KRYTON_PROVIDER` | `aws` (or `cloud:aws`) | `gcp` (or `cloud:gcp`) | `azure` (or `cloud:azure`) |
| API used | EC2 Query API, SigV4 | Compute Engine v1 REST, OAuth2 bearer | ARM REST (Compute and Network), bearer |
| Create | `RunInstances` with `ClientToken` | `instances.insert` with `requestId` | `PUT` NIC, then `PUT` VM (deterministic names) |
| Stop | `StopInstances` | `instances.stop` | `deallocate` (releases compute billing) |
| Delete | `TerminateInstances`; root volume and ENI have `DeleteOnTermination` | `instances.delete`; boot disk `autoDelete` | `DELETE` VM; OS disk and NIC created with `deleteOption=Delete` |
| Snapshot | EBS snapshot of the root volume | Disk snapshot of the boot disk | Managed-disk snapshot of the OS disk |
| Public IP | Off unless `network.publicIp` | Off unless `network.publicIp` | Not supported by the driver |

Capabilities shown in **Settings** and `GET /api/v1/capabilities`, the same for all three drivers: `snapshots` true, `ttl` true, `networks` false (the network profile is fixed in config), `console` false, `liveMigration` false, `goldenImages` false.

**Not implemented, so not advertised:** restoring a snapshot in place (`RestoreSnapshot` answers `501 UNSUPPORTED`; create a disk from the snapshot with the cloud's own tools), console access, per-request network selection, golden images, AMI/image creation from a machine, Windows, spot or preemptible instances, public IPs on Azure, and instance-identity credentials (metadata server).

## Windows is not supported

Windows templates are **rejected** on the cloud providers (`400`, "Windows machines are not supported on public clouds yet"), hidden in the create sheet, and the Images page says why. This follows the roadmap decision; use the `kubevirt` or `dockur` provider for Windows.

## Quick start

```bash
export KRYTON_PROVIDER=aws                       # or gcp, azure, cloud:aws
export KRYTON_CLOUD_CONFIG_FILE=/etc/kryton/cloud.json
export KRYTON_AUTH_MODE=apikey KRYTON_API_KEYS_FILE=/etc/kryton/keys.json
# credentials: see "Credentials"
krytonctl doctor --probe
```

`krytond` exits at start-up if the config is invalid or no credential source is configured.

## Config reference

`KRYTON_CLOUD_CONFIG_FILE` is one JSON file (unknown fields are rejected). **No credentials go in it.** Every limit has a conservative default so a missing key never means "unlimited".

| Key | Default | Meaning |
|---|---|---|
| `driver` | from `KRYTON_PROVIDER` | Must match it if both are set |
| `region` | required (AWS, Azure) | AWS region or Azure location. GCP derives its region from `zone` |
| `zone` | GCP: required | e.g. `europe-west4-a` |
| `account` | GCP, Azure: required | GCP project id, or Azure subscription id |
| `resourceGroup` | Azure: required | Use a **dedicated** group: the sweep lists it |
| `endpoint` | cloud default | API base URL override (tests, private endpoints) |
| `owner` | none | Stamped as tag `zyvor-owner`; machines and the sweep only see this owner. Use it when several Kryton installs share one account |
| `maxTtlMinutes` | 1440 | Largest TTL a create may ask for (hard cap 43200) |
| `maxMachines` | 5 | Live machines (any state but terminated, stopped ones included) across all projects |
| `maxVcpu` | 16 | Sum of preset vCPUs of those machines plus the new one |
| `maxDiskGiB` | 100 | Largest boot disk |
| `maxSnapshotsPerMachine` | 5 | Snapshot cap per machine |
| `maxHourlyCostUsd` | 0 (off) | Ceiling for the sum of `hourlyUsd` of live machines plus the new one. Needs `hourlyUsd` on every size |
| `network.subnet` | required | AWS subnet id; GCP subnetwork path; Azure subnet resource id |
| `network.network` | GCP | VPC network (optional when `subnet` is a full path) |
| `network.securityGroups` | none | AWS security group ids; Azure NSG resource id (first one used); GCP **network tags** that select firewall rules |
| `network.publicIp` | false | AWS and GCP only |
| `sizes` | see below | Presets keyed by name |
| `images` | see below | Template id to image reference |
| `reaper.*` | see below | TTL reaper and orphan sweep |

Kryton never creates networks, subnets, security groups or NSGs. Create them with your infrastructure-as-code and put their ids in the config. AWS never launches into a default VPC: `network.subnet` is mandatory.

### Size mapping

A create asks for `compute.cpu` and `compute.memoryMiB`; the provider picks the **smallest preset that covers both** and refuses anything bigger than the largest preset (`400`, listing the presets). Defaults (override or add any key under `sizes`):

| Preset | vCPU / MiB | AWS | GCP | Azure |
|---|---|---|---|---|
| `small` | 2 / 4096 | `t3.medium` | `e2-medium` | `Standard_B2s` |
| `medium` | 4 / 16384 | `m5.xlarge` | `e2-standard-4` | `Standard_D4s_v5` |
| `large` | 8 / 32768 | `m5.2xlarge` | `e2-standard-8` | `Standard_D8s_v5` |

**[verify]** availability and quota of each type in your region. Prices are never built in: set `hourlyUsd` yourself from the vendor's pricing page if you want a cost ceiling.

```json
"sizes": { "small": { "cpu": 2, "memoryMiB": 4096, "instanceType": "t3a.medium", "hourlyUsd": 0.0 } }
```

### Image mapping

The same template ids the console lists (`ubuntu-22.04`, `debian-12`, ...) map to a per-cloud image reference. Defaults exist **only** for public marketplace images; every default is **[verify]**. Anything else needs an `images` entry, otherwise the template shows "Needs an image mapping" and a create answers `400`.

| Template | AWS (newest match wins) | GCP family | Azure marketplace |
|---|---|---|---|
| `ubuntu-22.04` | owner `099720109477` (Canonical), name `ubuntu/images/hvm-ssd/ubuntu-jammy-22.04-amd64-server-*` | `projects/ubuntu-os-cloud/global/images/family/ubuntu-2204-lts` | Canonical / `0001-com-ubuntu-server-jammy` / `22_04-lts-gen2` |
| `ubuntu-24.04` | owner `099720109477`, name `ubuntu/images/hvm-ssd-gp3/ubuntu-noble-24.04-amd64-server-*` | `projects/ubuntu-os-cloud/global/images/family/ubuntu-2404-lts-amd64` | Canonical / `ubuntu-24_04-lts` / `server` |
| `debian-12` | owner `136693071363`, name `debian-12-amd64-*` | `projects/debian-cloud/global/images/family/debian-12` | Debian / `debian-12` / `12-gen2` |

Entry shapes: AWS `{"id": "ami-..."}` or `{"owner": "...", "namePattern": "..."}`; GCP `{"id": "<image path>"}` or `{"family": "projects/<p>/global/images/family/<f>"}`; Azure `{"id": "<image resource id>"}` or `{"publisher","offer","sku","version"}` (`version` defaults to `latest`). Prefer pinned AMI ids, image ids or a version in production: "latest" changes under you.

The guest gets a `#cloud-config` user-data document (user, SSH keys, hostname). **Azure requires an SSH key** (`initialization.sshAuthorizedKeys`, password login is disabled); the others only need one to log in.

## Mandatory TTL

Every cloud machine **must** carry a TTL. The API field is `ttlMinutes` (a create with `0` or none is refused with `400`; `KRYTON_DEFAULT_TTL_MINUTES` fills it when omitted) and it may not exceed `maxTtlMinutes`. The console defaults the field to 60 for these providers and refuses 0.

The expiry is written to the cloud as `zyvor-expires` at create time. Two things enforce it:

1. Kryton's own TTL reconciler (deletes through the normal API, with audit and events).
2. The provider's **reaper**, a backstop that works from the cloud tags alone and runs `expiredGraceMinutes` later.

Extending a machine's TTL in Kryton (`PUT .../ttl`) is a Kryton-side override; the cloud tag is not rewritten, so the reaper still removes the VM `expiredGraceMinutes` after the **original** expiry. Recreate with a longer TTL (up to `maxTtlMinutes`) if you need longer.

## Tags and labels on everything

Applied at creation (never added afterwards) to the VM, and where the cloud allows it to the disk, NIC and snapshots:

| Key | Value |
|---|---|
| `created-by` | `kryton` |
| `zyvor-tenant` | the Kryton project |
| `zyvor-id` | the Kryton machine id (UUID) |
| `zyvor-expires` | RFC 3339 expiry (GCP: epoch seconds, labels cannot hold `:`) |
| `zyvor-name`, `zyvor-image`, `zyvor-size`, `zyvor-disk`, `zyvor-created` | enough to rebuild the machine view from the cloud alone |
| `zyvor-owner` | only when `owner` is set |
| `zyvor-l-<key>` | the machine's Kryton labels (GCP lowercases and sanitises keys and values) |

AWS also sets `Name`. The cloud is the only source of truth: Kryton keeps no machine database for these providers, so `List` and `Get` read by tag. GCP label values are lowercased and limited to `[a-z0-9_-]`; the driver maps `.` to `_` for template ids and back.

## Reaper and orphan sweep

`RunReaper` starts with `krytond` (unless `reaper.disabled`), waits 10 seconds, then sweeps every `reaper.intervalSeconds`.

Each pass lists **everything tagged `created-by=kryton`** (and `zyvor-owner` when configured) and deletes:

- **expired** machines: `zyvor-expires` is more than `expiredGraceMinutes` ago;
- **orphans**: tagged `created-by=kryton` but missing or with unparseable `zyvor-id`, `zyvor-tenant` or `zyvor-expires`, once older than `orphanGraceMinutes`;
- **snapshots** that are expired, or whose source machine no longer exists (older than `orphanGraceMinutes`). Machines go first, so their snapshots follow in the same pass.

It never touches resources without the `created-by` tag, nor machines of a project that is not in `KRYTON_PROJECTS`.

| `reaper.` key | Default | |
|---|---|---|
| `disabled` | false | Turn the loop off (not recommended) |
| `dryRun` | false | Log what would be deleted, delete nothing. The doctor warns while it is on |
| `intervalSeconds` | 300 | At least 10 |
| `expiredGraceMinutes` | 10 | Lets Kryton's own reconciler go first |
| `orphanGraceMinutes` | 30 | Protects machines that are still being tagged or created |
| `maxDeletesPerSweep` | 20 | Rate limit; the rest is `deferred` to the next pass |
| `deleteIntervalMs` | 250 | Pause between deletions; a throttled response stops the pass |

Idempotent: machines already `terminating` are skipped, deleting a missing resource succeeds, and a second pass finds nothing left to do. **Gaps:** Azure NICs left by a failed create are cleaned best-effort only (the VM create deletes its NIC when refused), and a snapshot that survives `Delete` is picked up by the sweep, not retried immediately. Stopped machines still bill for disks; the TTL deletes them like any other.

## Guardrails

`Create` is refused **before any cloud call that spends money** when:

| Rule | Error |
|---|---|
| Windows or dockur options | `400` |
| no `ttlMinutes`, or above `maxTtlMinutes`; disk above `maxDiskGiB`; unknown template; no image mapping; no size preset big enough; `network.networkId` set | `400` |
| live machines would exceed `maxMachines`, or vCPU `maxVcpu`, or estimated cost `maxHourlyCostUsd` | `409` `BUDGET_EXCEEDED` (`provider.ErrBudget`) |
| snapshots per machine above `maxSnapshotsPerMachine` | `409` `BUDGET_EXCEEDED` |
| quota or capacity exhausted at the cloud | `409` `PRECONDITION_FAILED` |
| same name in the project, different request | `409` `CONFLICT` |

Guardrail checks and the launch run under one lock, so concurrent creates cannot both squeeze under a limit. These caps count **everything with the tags**, so they bound Kryton's spend, not the account's.

### Idempotency

Each create derives a cloud token (AWS `ClientToken`, GCP `requestId`, Azure deterministic resource names) from project, name, template, size, disk, TTL and the current hour. A retry after a lost response re-sends the same token and finds the same VM; the provider also recognises a live machine of the same name and spec created in the last hour and returns it instead of a conflict. After an hour, the same name is a conflict until the old machine is gone.

## Credentials

Credentials come **only** from the environment, credential files and token files. They are refreshed 5 minutes before expiry, never logged, never echoed in errors, and never part of the config JSON. Instance-identity (metadata server) sources are not implemented.

| Cloud | Sources, first match wins |
|---|---|
| AWS | `AWS_ACCESS_KEY_ID` + `AWS_SECRET_ACCESS_KEY` (+ `AWS_SESSION_TOKEN`); web identity: `AWS_WEB_IDENTITY_TOKEN_FILE` + `AWS_ROLE_ARN` (+ `AWS_ROLE_SESSION_NAME`) through `AssumeRoleWithWebIdentity`, re-read on each refresh so rotated tokens work; shared credentials file (`AWS_SHARED_CREDENTIALS_FILE` or `~/.aws/credentials`, `AWS_PROFILE`) |
| GCP | `GOOGLE_OAUTH_ACCESS_TOKEN` (static, **not refreshed**: dev only); otherwise `GOOGLE_APPLICATION_CREDENTIALS` naming a `service_account` key (JWT bearer) or an `external_account` file (workload identity federation: subject token read from `credential_source.file`, optional service-account impersonation) |
| Azure | `AZURE_ACCESS_TOKEN` (static, **not refreshed**: dev only); otherwise `AZURE_TENANT_ID` + `AZURE_CLIENT_ID` with `AZURE_FEDERATED_TOKEN_FILE` (workload identity, client assertion) or `AZURE_CLIENT_SECRET`; `AZURE_AUTHORITY_HOST` overrides the login host |

Prefer the federated/web-identity paths over static keys (see the cloud identity-federation design). Keep key files `0600`. Static keys belong in a throwaway account only.

## Doctor

`krytonctl doctor` (offline) validates the config, names the credential source (never the secret), summarises limits, warns about unmapped default templates and about a disabled or dry-run reaper. `krytonctl doctor --probe` (`GET /api/v1/doctor?probe=1`) additionally obtains credentials and makes **one read-only call**: `DescribeRegions` for the region (AWS), listing one instance in the zone (GCP), reading the resource group (Azure).

## IAM sketches (unreviewed examples)

Do not paste these into an account. They show the least-privilege **shape**: act only on resources carrying `created-by=kryton`, and restrict who can set that tag.

**AWS** (condition keys **[verify]**; `RunInstances` also needs the image, subnet, security group, volume and network-interface resources):

```json
{ "Version": "2012-10-17", "Statement": [
  { "Effect": "Allow", "Action": ["ec2:RunInstances"], "Resource": "arn:aws:ec2:<REGION>:<ACCOUNT>:instance/*",
    "Condition": { "StringEquals": { "aws:RequestTag/created-by": "kryton" } } },
  { "Effect": "Allow", "Action": ["ec2:RunInstances"], "Resource": ["arn:aws:ec2:<REGION>::image/*", "arn:aws:ec2:<REGION>:<ACCOUNT>:subnet/<SUBNET>",
    "arn:aws:ec2:<REGION>:<ACCOUNT>:security-group/<SG>", "arn:aws:ec2:<REGION>:<ACCOUNT>:network-interface/*", "arn:aws:ec2:<REGION>:<ACCOUNT>:volume/*"] },
  { "Effect": "Allow", "Action": ["ec2:StartInstances", "ec2:StopInstances", "ec2:TerminateInstances", "ec2:DeleteSnapshot"], "Resource": "*",
    "Condition": { "StringEquals": { "aws:ResourceTag/created-by": "kryton" } } },
  { "Effect": "Allow", "Action": ["ec2:CreateSnapshot"], "Resource": "*" },
  { "Effect": "Allow", "Action": ["ec2:CreateTags"], "Resource": "*",
    "Condition": { "StringEquals": { "ec2:CreateAction": ["RunInstances", "CreateSnapshot"] } } },
  { "Effect": "Allow", "Action": ["ec2:DescribeInstances", "ec2:DescribeImages", "ec2:DescribeSnapshots", "ec2:DescribeRegions"], "Resource": "*" }
] }
```

**GCP:** a custom role limited to `compute.instances.{create,delete,get,list,start,stop,setLabels,setMetadata}`, `compute.disks.{create,get,list,createSnapshot,useReadOnly}`, `compute.snapshots.{create,delete,get,list,setLabels}`, `compute.subnetworks.use`, `compute.images.useReadOnly` on the image projects, granted on one project. A label-based IAM condition on `created-by` for delete **[verify which resources support it]**.

**Azure:** a custom role scoped to **one resource group** with `Microsoft.Compute/virtualMachines/{read,write,delete,start/action,deallocate/action}`, `Microsoft.Compute/disks/{read,write,delete}`, `Microsoft.Compute/snapshots/{read,write,delete}`, `Microsoft.Network/networkInterfaces/{read,write,delete,join/action}`, plus `subnets/join/action` on the network resource group **[verify the exact action list]**. The resource group is the boundary; Azure tag conditions for compute actions are limited.

## Cost warnings

- **Real VMs cost real money from the moment they start.** Stopped machines still pay for disks (and, on GCP and AWS, any reserved addresses). Deleting is the only way to stop all charges.
- The guardrails count Kryton's own machines, with prices only if **you** configure `hourlyUsd`. They are not a billing control: set a cloud **budget alert** and quota limits too.
- A leaked machine costs until it is found: keep the reaper on, watch its `cloud sweep` log lines, and check the cloud console for `created-by=kryton` resources after the first runs.
- Public IPs, NAT gateways, snapshots, and data egress are billed separately and outside the caps.
- IMDSv2 only, hop limit 1 (AWS) is requested at launch so guests behind NAT cannot read the host's credentials **[verify]**.

## Errors you will see

| Situation | HTTP | Code |
|---|---|---|
| Bad input, TTL, Windows, no mapping | 400 | `INVALID_REQUEST` |
| Guardrail refusal | 409 | `BUDGET_EXCEEDED` |
| Cloud quota or capacity, throttling | 409 | `PRECONDITION_FAILED` (throttling is retried with backoff first) |
| Restore snapshot | 501 | `UNSUPPORTED` |
| Credentials rejected | 5xx | generic message, no account detail |

HTTP calls retry up to 3 times on throttling, 5xx and network errors with jittered exponential backoff (honouring `Retry-After` up to 60 s).

## Proof levels

| Area | Level |
|---|---|
| SigV4 against the AWS documentation worked example, request shapes, tags, idempotency, retries, error mapping for all three drivers | Unit and `httptest` fake servers |
| TTL, orphan sweep, dry run, rate limit, guardrails, image and size tables | Unit tests with a fake cloud and clock |
| Credential sources and refresh (env, files, web identity, JWT bearer, federation) | `httptest` token servers and a fake clock |
| Anything on a real cloud: real image names and owners, launch times, error codes, quotas, IAM conditions, Azure `$expand=instanceView` on lists, snapshot behaviour | **Never run** |
