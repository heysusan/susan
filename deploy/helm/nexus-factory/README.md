# nexus-factory chart

This chart deploys the software factory on a remote Kubernetes cluster: Forgejo (code, PRs, image registry), the dashboard, the operator, the `nexus-cq` Kueue queue and the observability stack (kube-prometheus-stack, Loki, Tempo, Alloy). The public services are served on `*.<domain>` (`*.kube.home` by default, `*.nexus.kube.home` on nexus), reachable from the local network and through the WireGuard VPN `nexus0`.

| Address | Service |
|---|---|
| `https://forgejo.kube.home` | Forgejo, and its image registry |
| `https://dashboard.kube.home` | Dashboard |
| `https://grafana.kube.home` | Grafana (Prometheus, Loki and Tempo sources) |

With the default values, the dashboard has no authentication: anyone who reaches the ingress of a node, from the local network or the VPN, opens it. Do not expose it anywhere else. On the nexus cluster, people sign in to it through Forgejo (see [Single sign-on](#single-sign-on)).

## Prerequisites

The installation fails, with a message that names the missing item, if cert-manager or Kueue is absent.

1. **An ingress controller** (`ingress.className`, `nginx` by default) and a `*.kube.home` name that resolves to it from your workstations **and from the cluster nodes**: the kubelet pulls the images from `forgejo.kube.home`.
2. **cert-manager**, in the `cert-manager` namespace:

   ```
   helm install cert-manager oci://quay.io/jetstack/charts/cert-manager -n cert-manager --create-namespace --set crds.enabled=true
   ```

3. **Kueue**, in a version that serves `kueue.x-k8s.io/v1beta2` (the chart checks it). Follow the Kueue installation page, then check: `kubectl api-versions | grep kueue.x-k8s.io/v1beta2`.
4. **A default storage class** for the volumes of Forgejo, the dashboard, Prometheus, Grafana, Loki and Tempo. `persistence.storageClass` sets the one of Forgejo and the dashboard, except the Forgejo volume when `forge.volume.replicated` is true: Forgejo then mounts `forgejo-data-replicated`, whose class is `forge.volume.replicatedStorageClass` (see [Replicated Forgejo volume](#replicated-forgejo-volume)); the one of the subcharts is set in their own values (`kube-prometheus-stack.prometheus.prometheusSpec.storageSpec`, `kube-prometheus-stack.grafana.persistence.storageClassName`, `loki.singleBinary.persistence.storageClass`, `tempo.persistence.storageClassName`).

cert-manager and Kueue stay outside the chart: their resources (`ClusterIssuer`, `ClusterQueue`) go through their webhooks, which are not ready within the same installation.

## Install

Install in the `nexus-system` namespace. Do not add `--wait`: the dashboard waits for images that are pushed only after the installation. Keep `--timeout 15m`: Helm waits for the bootstrap Job, which itself waits for the first start of Forgejo (image pull included), and the default limit of five minutes can be exceeded.

```
helm repo add prometheus-community https://prometheus-community.github.io/helm-charts
helm repo add grafana https://grafana.github.io/helm-charts
helm dependency build deploy/helm/nexus-factory
helm install nexus deploy/helm/nexus-factory -n nexus-system --create-namespace --timeout 15m
```

The command returns when the bootstrap Job has finished. The Job waits for Forgejo, then creates the `gplanchat` account, the read token of the dashboard (held by `forgejo-forge` and `nexus-dashboard-clone`) and the private repository `gplanchat/nexus-dashboard`. It runs again on every `helm upgrade` and recreates nothing that exists.

The dashboard token, named `nexus-dashboard-<UTC time>`, carries the scopes `read:repository` (repositories, files, pull requests, commit statuses), `read:issue` (milestones) and `read:organization` (`GET /orgs`). The annotation `nexus.dashboard/token-scopes` of `forgejo-forge` records them. The Job mints a new token, writes it to both Secrets and restarts the dashboard when that annotation is missing or lists other scopes, or when the stored token answers 401. The previous token stays valid in Forgejo: revoke the stale `nexus-dashboard-*` tokens of `forge.user` (`Settings > Applications`), keeping the most recent one.

Then, in this order:

1. **Trust the `nexus-ca` authority on every node**, so that containerd accepts the certificate of `forgejo.kube.home`:

   ```
   kubectl -n cert-manager get secret nexus-ca -o jsonpath='{.data.ca\.crt}' | base64 -d
   ```

   Put this certificate in the containerd certificates folder for the host `forgejo.kube.home` (`certs.d/forgejo.kube.home/ca.crt`). On your workstation, add it to the trust store of Docker and of your browser: the three `*.kube.home` addresses serve a certificate signed by this authority.
2. **Push the images** (local build, dated tag):

   ```
   deploy/helm/nexus-factory/push-images.sh
   helm upgrade nexus deploy/helm/nexus-factory -n nexus-system --reuse-values --set images.tag=<printed tag>
   ```

   The script pushes to the MicroK8s registry of the cluster (see [Deliver the images through the MicroK8s registry](#deliver-the-images-through-the-microk8s-registry)), with `images.registry=localhost:32000` and `images.owner=nexus` in your values. It no longer pushes to the registry of Forgejo, which needed the Forgejo administrator password: to use that registry, `docker login forgejo.<domain>` and push the three images yourself. The images of the `gplanchat` account are public in Forgejo: the nodes pull them without an `imagePullSecret`.
3. **Push the code** to `gplanchat/nexus-dashboard`, then restart the dashboard, which clones the repository at every start:

   ```
   git remote add forge https://forgejo.kube.home/gplanchat/nexus-dashboard.git
   git push forge main
   kubectl -n nexus-system rollout restart deploy/nexus-dashboard
   ```

4. **Prepare a project**: `deploy/new-project.sh <project>` creates its namespace, its `LocalQueue`, its network policy, the operator Role and the client certificate of its agents. It uses your current kubeconfig and Go.

The password of the Forgejo administrator (`gplanchat` account) is set with the procedure [Set the password of `forge.user`](#set-the-password-of-forgeuser). The password of Grafana (`admin` account):

```
kubectl -n nexus-system get secret grafana-admin -o jsonpath='{.data.admin-password}' | base64 -d; echo
```

## Install with access limited to some namespaces

An account limited to `nexus-system` and `nexus-forge` (the installation access of an agent) cannot create the cluster-scoped objects of the chart, nor write in the `cert-manager`, `observability` and `kueue-system` namespaces. An administrator creates these objects before the installation, and you disable their creation in the chart.

1. **Have an administrator review and apply `deploy/cluster-objects.yaml` and the CRDs**:

   ```
   kubectl apply -f deploy/cluster-objects.yaml
   kubectl apply --server-side -f deploy/helm/nexus-factory/crds/
   ```

   The file contains the operator's `ClusterRole` and `ClusterRoleBinding`, the binding that lets Prometheus read the Kueue metrics (see [RBAC](#rbac)), the two `ClusterIssuer` and the `nexus-ca` certificate, and the Kueue `ResourceFlavor` and `ClusterQueue`. The `crds/` folder holds two CRDs: `workflowruns.nexus.dashboard` (the runs) and `projects.nexus.dashboard` (the `Project` resource, cluster-scoped, which holds the repository of a project). It reproduces the chart rendering with `values-nexus.yaml`, where the Prometheus account is `kube-prom-stack-kube-prome-prometheus` in the `observability` namespace; with the default values, it is `nexus-prometheus` in `nexus-system`. Compare it with `helm template` before applying it: it does not follow the changes of the templates.
2. **Install with `rbac.createClusterObjects=false` and `--skip-crds`**:

   ```
   helm install nexus deploy/helm/nexus-factory -n nexus-system --create-namespace --timeout 15m --set rbac.createClusterObjects=false --skip-crds
   ```

The chart still writes in `observability` (ServiceMonitor, dashboards) and in `kueue-system` when observability is enabled: the installation account needs access to them, or the installation fails on these objects. Keep `rbac.createClusterObjects=false` on every `helm upgrade` (`--reuse-values` keeps it). Otherwise Helm tries to create objects that already exist, and the installation fails. `helm uninstall` does not delete the objects the administrator created: delete them by hand if you remove the factory.

## Deliver the images through the MicroK8s registry

On a cluster where the `registry` addon is enabled (`microk8s enable registry`), the nodes pull the images from `localhost:32000`, with no TLS and no trust to set up, and Forgejo is not in the path of the images. The registry has no authentication: do not expose it outside the cluster. A NodePort is open to the whole local network unless the nodes drop it: the `microk8s` Ansible role does (unit `nexus-registry-guard`, `iptables` raw table), and a `ufw` rule would not.

1. Push the images:

   ```
   deploy/helm/nexus-factory/push-images.sh
   ```

   The script asks for a `registry-push` access (a confirmation window opens), forwards the registry Service of the `container-registry` namespace to `localhost:5000`, builds and pushes the three images, checks each tag in the registry, then revokes the access. It reads no Secret. It refuses to push when files tracked by git are modified, because the image would match no commit: commit them, run the script from a clean worktree, or set `ALLOW_DIRTY=1` to push under a tag that ends with `-dirty`.

2. Install or upgrade with `images.registry=localhost:32000` and `images.owner=nexus` (already in `values-nexus.yaml`), and the tag the script prints.

The registry stores its images by path: the push address and the address used by the nodes can differ. The images live on a `hostpath` volume of a single node; if that node is lost, run `push-images.sh` again.

## On the nexus cluster

On the nexus cluster (MicroK8s, nodes `robbie`, `speedy`, `herbie`), the workstation does not call `helm` or `kubectl`: `nexushelm` and `nexusctl` wrap them, log every call, mask the values of Secrets and use accesses that you approve in a confirmation window (`nexusadm grant`). Read every `helm` command of this page as `nexushelm --nexusconfig <access> …` and every `kubectl` command as `nexusctl [--nexusconfig <access>] …`. The skill `nexus/infra/skills/nexusctl/SKILL.md` describes the accesses.

- **Values**: add `-f ../nexus/deploy/values-nexus.yaml`. It sets the domain `nexus.kube.home` (`forgejo.`, `dashboard.` and `grafana.` under it), Traefik as the Ingress class, the images at `localhost:32000`, and `forge.ssh.loadBalancerIP`, the MetalLB address of Forgejo SSH (`forge_ssh_address` of the inventory).
- **Cluster-scoped objects and the CRDs**: request an access with `nexusadm grant request cluster-objects --allow-sensitive --duration 30m` and these rules: `*:clusterroles.rbac.authorization.k8s.io:create,escalate`, `*:clusterroles.rbac.authorization.k8s.io/nexus-operator,clusterroles.rbac.authorization.k8s.io/kueue-metrics-reader:bind`, `*:clusterrolebindings.rbac.authorization.k8s.io:create,get,patch`, `*:clusterissuers.cert-manager.io,resourceflavors.kueue.x-k8s.io,clusterqueues.kueue.x-k8s.io,customresourcedefinitions.apiextensions.k8s.io:create,get,patch`, `*:namespaces:create,get,patch` and `cert-manager:certificates.cert-manager.io:create,get,patch`. Then `nexusctl --nexusconfig <access> create -f deploy/cluster-objects.yaml` and `nexusctl --nexusconfig <access> apply --server-side -f deploy/helm/nexus-factory/crds/`, which creates `workflowruns.nexus.dashboard` and `projects.nexus.dashboard`. `create` fits a new cluster; `apply` of the file also needs `get` on `clusterroles`. `escalate` without a name is close to cluster-admin: revoke the access right after.
- **Install**: run `nexushelm --nexusconfig read precheck nexus deploy/helm/nexus-factory -n nexus-system -f ../nexus/deploy/values-nexus.yaml --set rbac.createClusterObjects=false --skip-crds` to list the rights to request, then `nexushelm --nexusconfig <access> upgrade --install nexus …` with the same arguments, `--timeout 15m` and no `--wait`. The precheck does not see hooks: the access needs `get`, `list`, `watch` and `delete` on `jobs.batch` in `nexus-system` for the bootstrap Job. `escalate` and `bind` stay limited to `nexus-system` and `nexus-forge`. The precheck also lists `delete` on `secrets` in `nexus-system`: before it writes a revision, Helm deletes the release Secrets beyond `--history-max` (10 by default), and the `read` access cannot read Secrets to name them. Pass `--history-max 0` to the precheck and to the upgrade to drop that right.
- **Secrets**: `nexusctl` never shows a Secret value. The password of the Forgejo administrator is set with the procedure [Set the password of `forge.user`](#set-the-password-of-forgeuser). A Secret that holds a value you type is created with `nexusadm secret add <name>` and referenced as `SECRET:keyring/<name>`.
- **Images**: `deploy/helm/nexus-factory/push-images.sh` (see [Deliver the images through the MicroK8s registry](#deliver-the-images-through-the-microk8s-registry)). The nodes drop outside traffic to the NodePort `32000`.
- **Names and certificates on the workstation**: `ansible-playbook playbooks/site.yml --limit lanning --tags dns` makes `*.nexus.kube.home` resolve to the three nodes and `git.nexus.kube.home` to the MetalLB address only, and `--tags trust` trusts the `nexus-ca` authority. Both need a terminal that can ask for the sudo password.
- **Dashboard restart after a push** to the Forgejo repository: `nexusctl --nexusconfig <access> -n nexus-system rollout restart deploy/nexus-dashboard`, with `patch` on `deployments.apps` in `nexus-system`.
- **Git over SSH**: `git remote add forge ssh://git@git.nexus.kube.home/heysusan/susan-dev.git`, after adding your public key to your Forgejo account. At the first connection, compare the fingerprint that `ssh` shows with the one of the key you already know, printed by `ssh-keygen -F '[forgejo.nexus.kube.home]:30022' -l`. Forgejo keeps the same host key on its volume: accept the new name only when both fingerprints match. Switch an existing remote with `git remote set-url <remote> ssh://git@git.nexus.kube.home/<owner>/<repo>.git`. Port `30022` keeps working until the backlog entry "Remove the Forgejo SSH NodePort 30022" is done.

The address of `git.nexus.kube.home` is announced by one of `robbie`, `speedy` or `herbie`, over its Wi-Fi interface: the nodes of `wifi_nodes` and `lenny` never announce it. When the announcing node stops its speaker, another of the three takes the address over. SSH is lost for a few seconds when the announcing node reassociates to the Wi-Fi, twice an hour, and for as long as the Forgejo pod is down, since that pod stays on the node of its volume. After any manual `microk8s enable metallb`, run the play `Addons` again (`ansible-playbook playbooks/site.yml --limit herbie --tags addons -K`): it deletes the advertisement for every node that the addon may re-create.

Revoke each write access when the task is done: `nexusadm grant revoke <name>`.

## Single sign-on

With `sso.enabled` (true in `values-nexus.yaml`), people sign in to the dashboard with their Forgejo account. Forgejo acts as OpenID Connect provider, and the dashboard admits the members of team `nexus:users`, the team `users` of the Forgejo organisation `nexus`. The commands below use the values of nexus: domain `nexus.kube.home`, namespaces `nexus-system` and `nexus-forge`, release `nexus`.

### What is deployed and where

| Object | Namespace | Role |
|---|---|---|
| Deployment and Service `oauth2-proxy` (1 replica, port 4180) | `nexus-system` | Checks the session cookie of each dashboard request, and sends a browser without a session to Forgejo |
| Middleware `dashboard-auth` (Traefik `forwardAuth`) | `nexus-system` | Set on the dashboard Ingress; calls `oauth2-proxy` before each request |
| Ingress `oauth2-proxy`, path `/oauth2/` of `dashboard.nexus.kube.home` | `nexus-system` | Sign-in callback and sign-out, without the Middleware |
| Secret `oauth2-proxy` (keys `client-id`, `client-secret`, `cookie-secret`) | `nexus-system` | Created by hand (see [Create the OAuth2 application](#create-the-oauth2-application)); the chart reads it by name and does not render it |
| Secret `forgejo-bootstrap` (key `token`) | `nexus-forge` | API token of the bootstrap Job, rendered whatever `sso.enabled` and kept by `helm.sh/resource-policy: keep` |

The render fails when `ingress.className` is neither `public` nor `traefik`, since the Middleware works under Traefik only. The browser reaches Forgejo at `https://forgejo.nexus.kube.home`; `oauth2-proxy` calls its token, userinfo and keys endpoints at `http://forgejo.nexus-forge.svc:3000`, inside the cluster. The operator calls the dashboard through its Service, outside the Middleware; run pods do not reach it (their egress opens the operator port only). With `dashboard.networkPolicy.enabled` (on in `values-nexus.yaml`), the NetworkPolicy `nexus-dashboard` admits on port 8090 the pods of `dashboard.networkPolicy.ingressNamespace` (`ingress`, where MicroK8s runs Traefik) and the operator, and refuses every other pod of the cluster, which would otherwise skip the Middleware. The kubelet is not subject to it: probes and port-forwards keep working. `deploy/smoke-test.sh` reaches it through a port-forward (variable `NEXUS_ACCESS`, see the header of the script).

#### Routes of the `susan` command

The `susan` command presents the client token in an `Authorization: Bearer` header, which the sign-in does not accept. `oauth2-proxy` passes two route families with no session (`--skip-auth-route`), and the dashboard requires the client token on both:

| Route | Matched by `oauth2-proxy` |
|---|---|
| `POST /api/runs` | `POST=^/api/runs$`; `GET /api/runs`, the run list of the pages, keeps the sign-in |
| `/api/operator/v1/...`, the relay to the operator | `^/api/operator/v1/[A-Za-z0-9/_-]+$`, any method; a path with a dot or a percent sign keeps the sign-in |

`oauth2-proxy` compares the path without its query string, and the method of the call it receives. Traefik makes that call with `GET` unless the Middleware sets `preserveRequestMethod: true`, an option of Traefik 3.4 and later. On an older Traefik, `POST /api/runs` stays behind the sign-in and `susan submit` fails. After an upgrade of the chart or of MicroK8s, check it from a workstation:

```
curl -s -o /dev/null -w '%{http_code}\n' -X POST -H 'Content-Type: application/json' -d '{"project":"x","workflow":"y"}' https://dashboard.nexus.kube.home/api/runs
```

The dashboard answers `401` without a client token; without a body, it answers `400` first. A `302` means that the call still goes through the sign-in.

The access rule lives in Forgejo. The site administrator (the account `forge.user`, `gplanchat` on nexus) creates once:

- the organisation `nexus`, with `+ > New organisation`, visibility private;
- in that organisation, the team `users`, with `Teams > New team`: permission Read, "Access all repositories" off, no repository added. The team carries the dashboard access, not repository rights.

### Create the OAuth2 application

Create the application once, before you turn on `sso.enabled`. Without the Secret `oauth2-proxy`, the `oauth2-proxy` pod stays in `CreateContainerConfigError` and the dashboard answers 500.

1. Sign in to Forgejo as `forge.user`, open `Settings > Applications > Manage OAuth2 applications`, and create the confidential application `dashboard` with the redirect URI `https://dashboard.nexus.kube.home/oauth2/callback`. Forgejo shows its client ID and client secret.
2. Store the client secret, then a random value of 32 characters (the output of `openssl rand -hex 16`, for instance) for the cookie:

   ```
   nexusadm secret add dashboard-oidc
   nexusadm secret add dashboard-cookie
   ```

3. Request the access `oidc-secrets` and create the Secret:

   ```
   nexusadm grant request oidc-secrets --rule 'nexus-system:secrets:create,delete,patch' --secret keyring/dashboard-oidc --secret keyring/dashboard-cookie --allow-sensitive --duration 30m --holder <name> --reason "Create the Secret oauth2-proxy of the dashboard sign-in"
   nexusctl --nexusconfig oidc-secrets -n nexus-system create secret generic oauth2-proxy --from-literal=client-id=<client ID of dashboard> --from-literal=client-secret=SECRET:keyring/dashboard-oidc --from-literal=cookie-secret=SECRET:keyring/dashboard-cookie
   ```

To rotate the client secret, click "Regenerate secret" on the same Forgejo page; the previous secret stops working at once, so every dashboard session ends at its next refresh. Store the new secret with `nexusadm secret add dashboard-oidc`, then replace the Secret and restart `oauth2-proxy`. A Secret that holds a `SECRET:` reference is replaced with `delete` then `create`:

```
nexusadm grant request oidc-secrets --rule 'nexus-system:secrets:create,delete,patch' --rule 'nexus-system:deployments.apps/oauth2-proxy:get,patch' --secret keyring/dashboard-oidc --secret keyring/dashboard-cookie --allow-sensitive --duration 30m --holder <name> --reason "Rotate the client secret of the dashboard sign-in"
nexusctl --nexusconfig oidc-secrets -n nexus-system delete secret oauth2-proxy
nexusctl --nexusconfig oidc-secrets -n nexus-system create secret generic oauth2-proxy --from-literal=client-id=<client ID of dashboard> --from-literal=client-secret=SECRET:keyring/dashboard-oidc --from-literal=cookie-secret=SECRET:keyring/dashboard-cookie
nexusctl --nexusconfig oidc-secrets -n nexus-system rollout restart deploy/oauth2-proxy
```

### Second factor

`forge.twoFactorRequirement` sets the Forgejo setting `[security] GLOBAL_TWO_FACTOR_REQUIREMENT`: `none` in `values.yaml`, `admin` in `values-nexus.yaml`. It does not depend on `sso.enabled`: turning SSO off keeps the second factor of Forgejo. With `admin`, every site administrator, `forge.user` included, must enrol a second factor: until then, it sees the enrolment page of Forgejo after its password, and neither its Forgejo sign-in nor its dashboard sign-in completes.

Keep `admin` on a cluster where the operator prepares projects. With `all`, Forgejo also requires a second factor from the service accounts `nexus-<project>` that the operator creates, which have none: it answers 403 to their API calls, with a password or a token, and refuses their git clone over HTTPS (`info/refs not valid`). Every run of a project then fails at the clone, as the runs of `park` did on nexus on 2026-11-24. Switch to `all` only once these accounts are exempted.

For `forge.user`, once it has enrolled:

- the bootstrap Job calls the API with the token of `forgejo-bootstrap`, minted with `forgejo admin user generate-access-token`, and no longer with the password;
- the password no longer works for git over HTTPS, for the API, or for `docker login` to the Forgejo registry; tokens and SSH keys keep working. On nexus, the images go to the MicroK8s registry, which does not use Forgejo accounts.

Enrol `forge.user` before the first upgrade with `forge.twoFactorRequirement: admin`: until then, Forgejo answers 403 to the token of the bootstrap Job, and the Job fails. On an existing installation, run the upgrades with `--set sso.enabled=false --set forge.twoFactorRequirement=none` until the enrolment, then upgrade with `values-nexus.yaml` alone. The owner stores the recovery code with `nexusadm secret add forgejo-admin-recovery`.

### Add a person

1. In `Site administration > User accounts > Create user account`, create the Forgejo account with the email address of the person. An account created there is active at creation; an inactive account sees the activation page of Forgejo and does not reach the dashboard.
2. In the organisation `nexus`, add the account to team `users`.
3. The person signs in to Forgejo and enrols a second factor, then opens `https://dashboard.nexus.kube.home`.

Only people with full access go in team `users`: the dashboard does not filter runs by project.

### Sign out

Sign out of the dashboard at `https://dashboard.nexus.kube.home/oauth2/sign_out`. This clears the session cookies of `oauth2-proxy` only. The Forgejo session stays open, and the next dashboard sign-in from that browser passes without a password or a second factor: sign out of Forgejo too.

### Revoke a person

`prohibit_login` is the flag of a Forgejo account that stops its sign-in ("Disable sign-in" in `Site administration > User accounts > Edit`). The account keeps its repositories. The revocation takes three steps, and both Forgejo steps are needed:

1. Set `prohibit_login` on the account (`Site administration > User accounts`, or `PATCH /api/v1/admin/users/<name>`). Forgejo shows the "sign-in prohibited" page at the next web request of the account, and refuses its API calls, its personal and OAuth2 tokens, its SSH keys and git over HTTPS. You do not need to delete its tokens or SSH keys. This step does not stop the refresh of a dashboard session: Forgejo still answers the refresh grant of the account.
2. Remove the account from the teams of `nexus`. The next refresh of its dashboard session, within 1 hour, no longer finds `nexus:users`, and `oauth2-proxy` answers 403.
3. At least 1 hour after step 2, restart the dashboard. The restart closes the Mercure streams (the server-sent updates of the dashboard pages) that the open pages of the person still hold; the Middleware checks a stream when it opens, not while it lasts. A page that reconnects then goes through a refresh that no longer finds the team.

   ```
   nexusadm grant request dashboard-restart --rule 'nexus-system:deployments.apps/nexus-dashboard:get,patch' --duration 30m --holder <name> --reason "Close the open dashboard streams after a revocation"
   nexusctl --nexusconfig dashboard-restart -n nexus-system rollout restart deploy/nexus-dashboard
   ```

   A restart right after step 2 is too early: a page that reconnects with a session younger than 1 hour passes the Middleware without a refresh.

Bounds: the dashboard keeps a removed person for up to 1 hour, plus the open streams until step 3; Forgejo stops the account at its next request after step 1.

### Session limits

- Forgejo issues tokens valid for 1 hour, the refresh interval of `oauth2-proxy` (`--cookie-refresh=1h`). A refresh that fails, for instance while Forgejo is unreachable during the hourly outage of robbie, ends the session; the next request goes through Forgejo again.
- Forgejo keeps one refresh token per account and application. A dashboard sign-in of the same account from a second browser ends the dashboard session of the first browser at its next refresh.
- After the session ends, an open page stops updating and its actions fail until you reload it.

### Break-glass access

When the Forgejo sign-in fails, the Forgejo password form stays available: the chart sets no `FORGEJO__service__*` variable other than `DISABLE_REGISTRATION`.

- **Forgejo**: sign in as `forge.user` with the password shown by `nexusadm secret show forgejo-admin` and the second factor, or the recovery code shown by `nexusadm secret show forgejo-admin-recovery`. `nexusadm secret show` displays the value in a window and does not write it to standard output.
- **Dashboard**, Forgejo down or `oauth2-proxy` unavailable: forward the dashboard Service, then open `http://localhost:8090`.

  ```
  nexusadm grant request dashboard-pf --port-forward nexus-system --duration 1h --holder <name> --reason "<reason>"
  nexusctl --nexusconfig dashboard-pf -n nexus-system port-forward svc/nexus-dashboard 8090:8090
  ```

#### Set the password of `forge.user`

`forge.adminSecret.existing` decides who writes the Secret `forgejo-admin` of `nexus-forge`. False (`values.yaml`): the chart renders it with a generated password. True (`values-nexus.yaml`): the chart does not render it, and the owner writes it from the keyring. In both cases, the bootstrap Job reads it by name and applies its password to `forge.user` at every run. With the value true and no Secret `forgejo-admin`, the bootstrap Job fails on its first block.

To switch an installation to the value true, run in this order:

1. `nexushelm upgrade` with `forge.adminSecret.existing: true`. Helm keeps the generated Secret, which carries `helm.sh/resource-policy: keep`.
2. The procedure below, which replaces the Secret with the password of the owner.
3. The same `nexushelm upgrade` again: the bootstrap Job applies the new password.

After each upgrade, `nexusctl --nexusconfig <access> -n nexus-forge get secret forgejo-admin` shows that the Secret exists. Do not switch the value back to false: Helm refuses to take over the Secret written by hand, and the upgrade fails with `exists and cannot be imported into the current release`.

Run the procedure for the switch, and again when the password is lost:

```
nexusadm secret add forgejo-admin
nexusadm grant request forge-recovery --rule 'nexus-forge:secrets/forgejo-admin:get,delete,patch' --rule 'nexus-forge:secrets:create' --secret keyring/forgejo-admin --allow-sensitive --duration 30m --holder <name> --reason "Set the password of the Forgejo administrator"
nexusctl --nexusconfig forge-recovery -n nexus-forge delete secret forgejo-admin
nexusctl --nexusconfig forge-recovery -n nexus-forge create secret generic forgejo-admin --from-literal=password=SECRET:keyring/forgejo-admin
nexusctl --nexusconfig forge-recovery -n nexus-forge annotate secret forgejo-admin helm.sh/resource-policy=keep
```

The annotation keeps the Secret if a later upgrade stops rendering it. The next `nexushelm upgrade` of the chart reruns the bootstrap Job, which applies the password. Read it afterwards with `nexusadm secret show forgejo-admin`; the Secret is referenced as `SECRET:keyring/forgejo-admin` and its value never crosses `nexusctl`.

### Lost bootstrap token

The bootstrap Job mints a token, named `nexus-bootstrap-<UTC time>`, only when `forgejo-bootstrap` is empty or its token answers 401, and never deletes one. If the Secret `forgejo-bootstrap` is lost or emptied, the next run mints a new token and the previous one stays valid: revoke the stale `nexus-bootstrap-*` tokens in the Forgejo settings of `forge.user` (`Settings > Applications`), keeping the most recent one.

### Turn single sign-on off

1. Set `sso.enabled: false` and run `nexushelm upgrade`. Helm removes the Deployment, Service and Ingress `oauth2-proxy`, the Middleware `dashboard-auth` and the Middleware annotation of the dashboard Ingress. The dashboard is open again to whoever reaches it.

   The rest stays: the second factor of Forgejo (`forge.twoFactorRequirement` is a separate value), the Secrets `oauth2-proxy`, `forgejo-bootstrap` and `forgejo-admin`, and in Forgejo the application `dashboard`, the organisation `nexus` and its team, and the enrolled second factors. The bootstrap Job keeps using its token.
2. Optional: delete the application `dashboard` in the settings of `forge.user` (`Settings > Applications`), then the Secret and the keyring entries:

   ```
   nexusadm grant request oidc-secrets --rule 'nexus-system:secrets:create,delete,patch' --allow-sensitive --duration 30m --holder <name> --reason "Delete the Secret oauth2-proxy of the dashboard sign-in"
   nexusctl --nexusconfig oidc-secrets -n nexus-system delete secret oauth2-proxy
   nexusadm secret rm dashboard-oidc
   nexusadm secret rm dashboard-cookie
   ```

## Replicated Forgejo volume

On nexus, the Forgejo data (the SQLite database and the Git repositories under `/data`) can live on a Longhorn volume replicated on the three storage nodes, instead of the `microk8s-hostpath` volume of a single node. The commands below use the values of nexus.

### What Longhorn stores and where

The Ansible role `nexus/infra/roles/longhorn` installs Longhorn `1.13.0` (`longhorn_version` in `nexus/infra/inventory/group_vars/storage_nodes/main.yml`) in `longhorn-system`, from `herbie`:

```
cd nexus/infra && ansible-playbook playbooks/site.yml --limit storage_nodes --tags longhorn
```

- The group `storage_nodes` holds `robbie`, `speedy` and `herbie`. Each one carries the label `node.longhorn.io/create-default-disk=true`, and holds the Longhorn disk under `/var/lib/longhorn`, on its root disk. `lenny` and the Wi-Fi nodes hold no disk and run no Longhorn pod, so no pod on them can mount a Longhorn volume.
- Each volume has 3 replicas, one per storage node (`defaultReplicaCount: 3`, `replicaSoftAntiAffinity: false`). Each write waits for the three replicas over the wired network. With one node down, the volume runs on two replicas and rebuilds the third when the node returns.
- The class `longhorn` is not the default class (`microk8s-hostpath` stays the default) and has the reclaim policy `Retain`: deleting the PVC keeps the Longhorn volume.
- `nodeDownPodDeletionPolicy: do-nothing`: Longhorn never moves a volume because a node is `NotReady`. Moving Forgejo after the loss of its node is the [manual failover](#manual-failover).
- Longhorn schedules no replica on a disk with less than 25 % free (`storageMinimalAvailablePercentage`), keeps at most 5 snapshots per volume, and the volume of Forgejo carries `snapshotMaxSize: 21474836480` (20 GiB, in bytes: Longhorn rejects a value below twice the size of the volume).
- A drain of one storage node goes on while the two others hold a healthy replica (`nodeDrainPolicy: block-if-contains-last-replica`).

The Longhorn UI has no authentication, and the chart of Longhorn gets no Ingress and no NodePort. Reach it through `nexusctl port-forward` only, under an access that allows it:

```
nexusadm grant request longhorn-ui --port-forward longhorn-system --duration 1h --holder <name> --reason "Open the Longhorn UI"
nexusctl --nexusconfig longhorn-ui -n longhorn-system port-forward svc/longhorn-frontend 8091:80
```

Then open `http://localhost:8091`.

### The values `forge.volume.*`

| Value | Default | nexus | Effect |
|---|---|---|---|
| `forge.volume.replicatedStorageClass` | `""` | `longhorn` | Not empty: the chart renders the PVC `forgejo-data-replicated` in this class, with the size `forge.storage` and `helm.sh/resource-policy: keep`. |
| `forge.volume.replicated` | `false` | `false`, then `true` at step 5 of the migration | True: the volume `data` of Forgejo claims `forgejo-data-replicated`, and the pod gets a required node affinity on `node.longhorn.io/create-default-disk=true`. False: it claims `forgejo-data`. |

The PVC `forgejo-data` stays rendered whatever the value, so the switch between the two volumes is one value and both PVCs stay in the release. With `forge.volume.replicated: true` and an empty `forge.volume.replicatedStorageClass`, the render fails with `forge.volume.replicated needs forge.volume.replicatedStorageClass`.

The pod of Forgejo carries no toleration of its own. When its node stops reporting, Kubernetes evicts it after about 50 + 300 seconds; the pod then stays `Terminating`, its volume stays attached to the old node, and the replacement pod waits on a multi-attach error until you run the manual failover.

### Grants

Every cluster step of the migration runs under the access `forge-volume`. Request it with the rules that `nexushelm --nexusconfig read precheck nexus deploy/helm/nexus-factory -n nexus-system -f ../nexus/deploy/values-nexus.yaml` prints, plus the read rules of `--preset read-only` and these ones. The precheck lists only what the access `read` lacks, so the access that runs the upgrade needs the read rules too: without them, the upgrade fails on `get namespaces` (release revision 44 failed that way on 2026-11-25, without changing any object).

```
nexusadm grant request forge-volume --preset read-only <rules printed by the precheck> \
  --rule 'nexus-forge:deployments.apps/forgejo:get,patch' \
  --rule 'nexus-forge:jobs.batch:get,list,watch,create,delete' \
  --rule 'nexus-forge:pods:get,list,watch' \
  --rule 'nexus-forge:persistentvolumeclaims:get,list,create' \
  --rule 'nexus-forge:persistentvolumeclaims/forgejo-data-rehearsal:delete' \
  --rule '*:persistentvolumes:get,list' \
  --rule 'longhorn-system:volumes.longhorn.io:get,list,patch' \
  --rule 'longhorn-system:replicas.longhorn.io,nodes.longhorn.io:get,list' \
  --allow-sensitive --duration 1h --holder <name> --reason "Move the Forgejo volume to Longhorn"
```

Under this access, the only claim of `nexus-forge` you can delete is the scratch claim `forgejo-data-rehearsal`. The logs of the copy Jobs are read under the access `read`.

A drain of a storage node needs `create` on `pods/eviction` in every namespace, a subresource that only the resource `*` covers. It runs under its own access, `forge-drain`, revoked after the drain:

```
nexusadm grant request forge-drain --preset read-only --rule '*:nodes:patch' --rule '*:*:create' --allow-sensitive --duration 1h --holder <name> --reason "Drain a storage node"
nexusctl --nexusconfig forge-drain drain <node> --ignore-daemonsets --timeout 30m
nexusctl --nexusconfig forge-drain uncordon <node>
nexusadm grant revoke forge-drain
```

The manual failover runs under a third access, `forge-failover`, described in [Manual failover](#manual-failover).

### Migration

The release `nexus` carries values set at earlier upgrades outside `values-nexus.yaml`, such as `images.tag`. An upgrade with `values-nexus.yaml` alone resets them to the defaults of `values.yaml`. Before the first upgrade, save the values of the release, then check that the file holds no `volume:` key under `forge`, and that `git check-ignore -q .nexusctl/forge-volume/release-values.yaml` succeeds:

```
mkdir -p .nexusctl/forge-volume
nexushelm --nexusconfig forge-volume get values nexus -n nexus-system -o yaml > .nexusctl/forge-volume/release-values.yaml
```

Every upgrade of the migration and of the rollback is this command, run from `susan/`. The saved values come first and `values-nexus.yaml` last, so that the file of the repository decides `forge.volume`:

```
nexushelm --nexusconfig forge-volume upgrade nexus deploy/helm/nexus-factory -n nexus-system \
  -f .nexusctl/forge-volume/release-values.yaml -f ../nexus/deploy/values-nexus.yaml --timeout 15m
```

After each upgrade, compare `.nexusctl/forge-volume/release-values.yaml` with the output of `nexushelm --nexusconfig forge-volume get values nexus -n nexus-system -o yaml`. The difference shows keys under `forge.volume` only; any other key stops the sitting.

Run the cluster steps outside minutes 30 to 50 of the hour, when the hourly Wi-Fi outage of the nodes disturbs the API. Steps 3 to 7 run in one sitting: start it at minute 50 at the earliest, and pause before the next step once minute 30 comes.

1. Install Longhorn with the play above. Check under the access `read` that every pod of `longhorn-system` runs on a storage node, that `nodes.longhorn.io` lists the three storage nodes with one schedulable disk each, and that `get storageclass` shows `microk8s-hostpath` alone as default.
2. Save the values of the release, then run the upgrade with `values-nexus.yaml` as committed (`forge.volume.replicated: false`). Forgejo keeps `forgejo-data`; `forgejo-data-replicated` is created and `Bound`, and its Longhorn volume has 3 healthy replicas. Set its snapshot limit, where `<volume>` is the `spec.volumeName` of `forgejo-data-replicated`:

   ```
   nexusctl --nexusconfig forge-volume -n longhorn-system patch volumes.longhorn.io <volume> --type merge -p '{"spec":{"snapshotMaxSize":"21474836480"}}'
   ```

   The value is a byte count (20 GiB). Longhorn 1.13.0 rejects a value below twice the size of the volume, so 20 GiB is the smallest value it accepts for the 10 GiB of `forge.storage`.

   As `forge.user`, create the empty private repository `forge-volume-check` in the web interface of Forgejo. The check of step 6 and the failover reuse it.
3. Stop Forgejo, then wait until no pod of `app.kubernetes.io/name=forgejo` remains:

   ```
   nexusctl --nexusconfig forge-volume -n nexus-forge patch deployment forgejo --type merge -p '{"spec":{"replicas":0}}'
   nexusctl --nexusconfig forge-volume -n nexus-forge get pods -l app.kubernetes.io/name=forgejo -w
   ```

4. Copy the hostpath volume to the replicated volume, wait for the Job `forgejo-volume-copy-to-replicated` to complete, and check that its log ends with `copy verified`:

   ```
   deploy/forgejo-volume-copy/copy-job.sh forgejo-data forgejo-data-replicated | nexusctl --nexusconfig forge-volume -n nexus-forge create -f -
   nexusctl --nexusconfig read -n nexus-forge logs job/forgejo-volume-copy-to-replicated
   ```

   The Job mounts `forgejo-data` read-only at `/src`. Content found in the target is moved under `/dst/.before-copy-<UTC time>`, never deleted; the Job then copies with `cp -a` and compares both trees. A difference prints `copy differs:` and fails the Job.
5. Set `forge.volume.replicated: true` in `values-nexus.yaml`, commit it, then run the upgrade. The Deployment mounts `forgejo-data-replicated` and goes back to 1 replica: the three-way merge of Helm restores `spec.replicas` from the chart.
6. Check that Forgejo is ready and lists the same repositories, that each repository of `forge.user` clones over HTTPS and SSH and passes `git fsck`, then push a commit to `forge.user/forge-volume-check`.
7. Rehearse the copy back without switching Forgejo: stop Forgejo (step 3), copy into the scratch claim `forgejo-data-rehearsal` of class `microk8s-hostpath`, check that the log of the Job `forgejo-volume-copy-rehearsal` ends with `copy verified`, then delete the Job and the claim:

   ```
   deploy/forgejo-volume-copy/copy-job.sh forgejo-data-replicated forgejo-data-rehearsal | nexusctl --nexusconfig forge-volume -n nexus-forge create -f -
   nexusctl --nexusconfig read -n nexus-forge logs job/forgejo-volume-copy-rehearsal
   nexusctl --nexusconfig forge-volume -n nexus-forge delete job forgejo-volume-copy-rehearsal
   nexusctl --nexusconfig forge-volume -n nexus-forge delete pvc forgejo-data-rehearsal
   ```

   Bring Forgejo back with the patch of step 3 and `"replicas":1`, and check that the commit of step 6 is in a clone. `forgejo-data` is neither mounted nor written by this step: it keeps the state of the migration day.
8. Delete the copy Jobs, then revoke the access: `nexusadm grant revoke forge-volume`.

Forgejo is down from step 3 to step 5, and once during step 7.

### Rollback

- **Before Forgejo has started once on the replicated volume** (the upgrade of step 5 failed, or no Forgejo container reached `Started` with `forgejo-data-replicated` mounted): set `forge.volume.replicated: false` in `values-nexus.yaml`, commit it, then run the upgrade. Forgejo starts on `forgejo-data`.
- **After that first start**, always copy back, even when nobody has pushed: Forgejo writes to its SQLite database without any push (runner polling and task state, sessions, issues, webhook deliveries), and a switch without a copy loses those writes. Stop Forgejo (step 3), delete any earlier copy Job, then copy back and wait for the Job `forgejo-volume-copy-to-hostpath` to end with `copy verified`:

  ```
  deploy/forgejo-volume-copy/copy-job.sh forgejo-data-replicated forgejo-data | nexusctl --nexusconfig forge-volume -n nexus-forge create -f -
  nexusctl --nexusconfig read -n nexus-forge logs job/forgejo-volume-copy-to-hostpath
  ```

  Then set `forge.volume.replicated: false` in `values-nexus.yaml`, commit it, and run the upgrade. The former content of `forgejo-data` stays under `.before-copy-<UTC time>` on that volume.

Longhorn stays installed in both cases. The `.before-copy-*` directories stay too; removing them is up to you, once a backup of Forgejo exists.

### Manual failover

When the node that runs Forgejo is lost, nothing moves Forgejo: the volume stays attached to the lost node, and the forge, the runners and the sign-in stay down until you run the steps below, in this order. `nexusadm doctor` reports the node `NotReady`.

**Skipping step (a) on a node that still runs loses the writes of the old container**: Forgejo starts on another node while the old container still writes to its replica, and those writes are lost.

Request the access `forge-failover` when you start. The rule on `volumeattachments.storage.k8s.io` has the cluster scope, which needs `--allow-sensitive`. It carries `watch` because `nexusctl delete volumeattachment` waits for the deletion with a watch: without it, the command of step (c) prints `cannot watch resource volumeattachments`, although the deletion takes place.

```
nexusadm grant request forge-failover --preset read-only \
  --rule 'nexus-forge:pods:get,list,watch,delete' \
  --rule 'kueue-system:pods:get,list,delete' \
  --rule '*:volumeattachments.storage.k8s.io:get,list,watch,delete' \
  --duration 1h --holder <name> \
  --reason 'Move Forgejo off a stopped storage node' --allow-sensitive
```

a. **Confirm that the node is powered off.** `nexusadm node list` shows the node `NotReady`. `ping -c 3` of its wired address (`192.168.79.11` for `robbie`, `192.168.79.12` for `speedy`, `192.168.79.13` for `herbie`) and of its address on the home network gets no answer. When the node answers, it runs with a frozen API: power it off, or cut its power, then check again that it answers no ping. Do not stop MicroK8s first (`sudo microk8s stop`): on 2026-11-25, after that command on `speedy`, `findmnt` still showed the Longhorn volume mounted while the Longhorn engine was gone, and a commit pushed about 35 seconds before the stop ended as an empty loose object on the volume, with its ref pointing to it. Go on only once the node is off.

b. **Force-delete the Forgejo pod of the old node.** The pod is `Terminating` after the eviction (about 50 + 300 seconds after the loss), or still `Running` before it:

   ```
   nexusctl --nexusconfig forge-failover -n nexus-forge get pods -l app.kubernetes.io/name=forgejo -o wide
   nexusctl --nexusconfig forge-failover -n nexus-forge delete pod <pod> --grace-period=0 --force
   ```

   When the lost node also ran `kueue-controller-manager` (`nexusctl --nexusconfig forge-failover -n kueue-system get pods -o wide`), force-delete that pod the same way in `kueue-system`. Its webhooks match the pods of `nexus-forge` with `failurePolicy: Fail`, and block the creation of the replacement Forgejo pod until Kueue runs on another node.

c. **Delete the VolumeAttachment of the old node** when it remains. The first command gives the PV, the second lists its attachment on the old node:

   ```
   nexusctl --nexusconfig read -n nexus-forge get pvc forgejo-data-replicated -o jsonpath='{.spec.volumeName}'
   nexusctl --nexusconfig forge-failover get volumeattachments -o wide
   nexusctl --nexusconfig forge-failover delete volumeattachment <name>
   ```

d. **Wait for the new pod** until a pod is `Ready` on another storage node. A node without the image `codeberg.org/forgejo/forgejo:17` pulls it first, about 100 MB through the Internet:

   ```
   nexusctl --nexusconfig forge-failover -n nexus-forge get pods -l app.kubernetes.io/name=forgejo -o wide -w
   ```

e. **Check Git.** Both commands list the branches; once `metallb-git-ssh-ip` is implemented, check the MetalLB address too. Then revoke the access:

   ```
   git ls-remote ssh://git@forgejo.nexus.kube.home:30022/<forge.user>/forge-volume-check.git
   git ls-remote https://forgejo.nexus.kube.home/<forge.user>/forge-volume-check.git
   nexusadm grant revoke forge-failover
   ```

Measured duration on 2026-11-25, with `speedy` powered off: 1 min 27 s from the start of step (a) to the end of step (e), the pull of the image included (6 s, 83 MB). Add the 6 minutes to wait after the loss, and the time before you notice it. Request the access `forge-failover` while you wait: its confirmation took 12 s.

When the node comes back, Longhorn rebuilds its replica. The pod and the VolumeAttachment deleted at steps (b) and (c) are not recreated on it.

SSH reaches Forgejo through the NodePort `30022`, which every node opens, so a live node answers. HTTPS goes through the Traefik of any live node. The DNS of the workstation returns every node, and `git` tries the next address when one does not answer, which adds the connect timeout of the dead address to the first request.

### Measures

Measured on 2026-11-25, with the Forgejo volume holding 230 MB of data:

| Measure | Value |
|---|---|
| Memory of the pods of `longhorn-system` (`nexusctl --nexusconfig read top pod -n longhorn-system`) | `robbie` 269 Mi, `speedy` 216 Mi, `herbie` 216 Mi (`robbie` also runs the UI and the driver deployer) |
| Disk used under `/var/lib/longhorn` | about 459 MiB on each storage node: one full replica of the volume of Forgejo, whose `status.actualSize` is 480907264 bytes for 10 GiB allocated |
| Push of a commit of 100 MB of random data over SSH | 11.32 s on the hostpath volume, 13.44 s on the replicated volume, 14.62 s on the replicated volume with `core.fsync=committed` |
| Drain of the node that runs Forgejo (`robbie`) | drain done in about 10 s; Forgejo ready on `speedy` about 55 s after the start of the drain; the 3 replicas `running` again 2 minutes after the start |

### Replication is not a backup

Forgejo runs Git with `core.fsync=committed` and `core.fsyncMethod=batch` (`[git.config]`, set by the chart). Git's default on Linux leaves loose objects out of `fsync`: on 2026-11-25, a crash of the node after a push left the ref of that push on an empty object.

Longhorn replicates every write to the three nodes at once, a deleted repository or a corrupted SQLite file included. Replication protects Forgejo from the loss of one node; it is not a backup. The hostpath volume `forgejo-data` keeps only the state of the migration day. The backup of Forgejo is part of the backlog entry "Back up cluster data to the NAS `brain` over SMB", in `docs/backlog.md` of `heysusan/susan-dev`.

## Forgejo Actions runner

The chart runs one Forgejo Actions runner, the Deployment `forgejo-runner` in `nexus-forge`, with the label `test` and a capacity of 1. Its pod has two containers: `runner` (`forgejo-runner daemon`) and `dind`, a Docker daemon on `tcp://127.0.0.1:2375` through which the runner creates the containers of every job.

### Runner liveness

The runner can stop taking jobs without any error: the pod stays `Running` with both containers ready, the runner writes no log line, and the runs stay queued. This happened on 2026-11-18 and on 2026-11-25, and a `rollout restart` of the Deployment brought the runner back each time.

**What the probe checks.** A liveness probe on the container `runner` runs `sh /config/runner-liveness.sh <windowSeconds>` (file `files/runner-liveness.sh`, rendered into the ConfigMap `forgejo-runner`). The script asks the Docker API of `dind` for the container `create` events of the last `windowSeconds`. At least one event means the runner took a job in the window, and the probe passes. No event, or no answer from the API, fails the probe, and the kubelet restarts the container `runner`. Two other signals cannot tell an idle runner from a stuck one:

- the runner log: a healthy idle runner writes nothing when it polls Forgejo, so an old log line proves nothing;
- the read counter of the runner process, `/proc/1/io`: the container runs as uid 1000, which gets `Permission denied` on that file.

Runner 13.2.0 has no health or metrics endpoint.

**Why `runner-heartbeat` exists.** An idle runner creates no container either. The workflow `.forgejo/workflows/runner-heartbeat.yml` puts one job on the label `test` every 10 minutes; its only step runs `true`, with no checkout and no secret. A healthy runner therefore creates a container at least three times per window of 30 minutes, and the probe fails only after three heartbeats in a row create none. Forgejo runs a scheduled workflow only from the default branch: the heartbeat runs from `main` only, and a branch or a pull request does not feed the probe.

**Read the event.** A failed probe prints one line, which Kubernetes puts in the `Unhealthy` event of the pod:

```
nexusctl -n nexus-forge get events --field-selector involvedObject.kind=Pod,reason=Unhealthy
```

| Message | Meaning |
|---|---|
| `Liveness probe failed: no container created on dind from 2026-11-25T20:18:00Z to 2026-11-25T20:48:00Z (window 1800 s)` | No job created a container in that window, in UTC. Look at the Actions page of `heysusan/susan-dev` for the runs of `runner-heartbeat` in that period. |
| `Liveness probe failed: the Docker API of dind at http://127.0.0.1:2375 did not return its events for … to …` | `dind` did not answer within 10 seconds, or answered with an HTTP error. Read the logs of the container `dind`. |

The restart count of the container `runner` shows how many restarts the probe caused:

```
nexusctl -n nexus-forge get pod -l app.kubernetes.io/name=forgejo-runner -o jsonpath='{.items[0].status.containerStatuses[?(@.name=="runner")].restartCount}'
```

**The values `forge.runner.liveness.*`.**

| Value | Default | Effect |
|---|---|---|
| `forge.runner.liveness.enabled` | `true` | False: the container `runner` has no liveness probe. The ConfigMap keeps the script. |
| `forge.runner.liveness.windowSeconds` | `1800` | Period, in seconds, in which `dind` must report at least one container `create` event. |
| `forge.runner.liveness.periodSeconds` | `300` | Time between two checks. |
| `forge.runner.liveness.timeoutSeconds` | `15` | Time the kubelet gives the script; above the 10-second limit of its call to `dind`, so the script prints its own line first. |
| `forge.runner.liveness.failureThreshold` | `1` | Failed checks in a row before the restart. The window already covers three heartbeats. |
| `forge.runner.liveness.initialDelaySeconds` | `1800` | Delay before the first check, after every start of the container, a restart by the probe included. `dind` keeps its events in memory and starts empty with the pod, so the first check needs a full window of heartbeats. |

With the defaults, the probe restarts a stuck runner at most `windowSeconds + periodSeconds`, 35 minutes, after its last job. The annotation `checksum/liveness` of the pod hashes the script, so an upgrade that changes the script recreates the pod.

**Limits.**

- The probe restarts the container `runner` only, not `dind` nor the pod. The restart starts a new `forgejo-runner daemon` with the same registration against the same `dind`, while both incidents were fixed by a restart of the pod. When `restartCount` keeps growing, by one every `initialDelaySeconds + periodSeconds` (35 minutes) at most, and runs stay queued, restart the pod under an access that allows it:

  ```
  nexusctl --nexusconfig <access> -n nexus-forge rollout restart deploy/forgejo-runner
  ```

- When the Forgejo scheduler stops, or Forgejo is down, no heartbeat runs and the probe restarts a healthy runner every 35 minutes at most. Compare a growing `restartCount` with the state of Forgejo before you restart the pod.
- A job on the label `test` longer than the window blocks the heartbeat, since the capacity is 1: the probe restarts the runner and kills that job. Keep the jobs on `test` under about 30 minutes, or raise `windowSeconds` with them.
- The job image `node:20-bookworm` is pulled into `dind`, whose storage starts empty with the pod. When the pull fails (Docker Hub limit, network outage), the job creates no container and the probe restarts a runner that cannot help. The window covers an outage of about 20 minutes.
- A restart during a job leaves the job container on `dind`, and Forgejo marks the task failed, as after a `rollout restart`.

To turn the probe off, set `forge.runner.liveness.enabled: false` and run the upgrade: the pod is recreated without the probe. The heartbeat can stay; it costs one short job every 10 minutes.

## Upgrade

The generated secrets (token key, API token, Forgejo password, webhook secret) are kept from one upgrade to the next. Push the new version with `push-images.sh`, then run `helm upgrade ... --set images.tag=<tag>`. To roll back, run `helm upgrade` again with the previous tag.

Helm installs the CRDs of the `crds/` folder once and never updates them. Before every `helm upgrade` that changes the `workflowruns` or the `projects` CRD, apply them:

```
kubectl apply --server-side -f deploy/helm/nexus-factory/crds/
```

The kube-prometheus-stack CRDs need the same step when you change its major version: follow the release notes of the subchart.

After the renewal of an operator certificate, restart the operator: `kubectl -n nexus-system rollout restart deploy/nexus-operator`.

### Upgrade to the two-container run pod

The version that introduces `nexus-agent` changes the operator, the dashboard, the `nexus-runner` image and the chart together: the run protocol, the pod of a run and the routes of the dashboard move in the same step. Deploy them as one block:

1. Wait until no run is in progress. A pod started by the previous operator speaks the previous protocol and its run would be marked lost.
2. Push the three images of the new version, then run `helm upgrade` with its tag. Do not upgrade the operator without the `nexus-runner` image of the same tag, nor the reverse.
3. Run `deploy/new-project.sh <project>` again for each existing project: it adds to the operator's Role the rights on the `PersistentVolumeClaim` of the run journals, and rewrites the network policy, which no longer opens the dashboard port to the run pods.

To roll back, run `helm upgrade` again with the previous tag, with no run in progress. No data migrates: a suspended run keeps its state file in the dashboard database. A run that started under the new version cannot be resumed by the previous one.

## The pod of a run

The operator starts one Job per run, with two containers of the same `nexus-runner` image:

| Container | Command | Role | Holds |
|---|---|---|---|
| `agent` (main) | `nexus-agent` | Runs `awf` and the steps of the workflow. Its exit code is the result of the Job. | The inputs of the workflow. No token, no client certificate. |
| `collector` (native sidecar) | `nexus-collector` | Receives the messages of `nexus-agent` and of the plugin on a Unix socket, writes them to its journal, relays them to the operator. The only way out of the pod towards the control plane. | The client certificate, the run token, the journal volume. |

The journal is a `PersistentVolumeClaim` named `nexus-journal-<run>`, created with the Job and owned by the `WorkflowRun`. When the pod ends before the operator acknowledged the result, the operator starts a catch-up Job (`nexus-catchup-<run>`, `nexus-collector --drain`) on that volume, then deletes it. The volume is local to the node of the pod: the loss of the node loses the journal, and the run is marked lost at the end of the catch-up delay.

### Limits and thresholds

| Setting | Default | Effect |
|---|---|---|
| Memory window | 1,000 messages or 50 MB | Unacknowledged messages kept in memory by the collector; beyond it they are read back from the journal when sent |
| Late delivery | 5 min | First alert: age of the oldest unacknowledged message |
| Very late delivery | 15 min | Second alert, at error level |
| Journal disk | 500 MB | Limit of the unacknowledged messages on disk; at the limit a new message is refused. Size of the journal volume: 500 Mi |
| Disk alert | 50 % | Alert, once per crossing |
| Pause | 90 % | The collector asks `nexus-agent` to suspend `awf` |
| Resume | 30 % | The collector asks `nexus-agent` to resume `awf`, only after a pause |
| Delivery | 30 s | Longest wait of `nexus-agent` for the delivery confirmation after the end of `awf` |
| Catch-up | 24 h | Longest life of the catch-up Job (`NEXUS_COLLECTOR_DRAIN_MAX` in its container); beyond it the run is marked lost |

The alerts are JSON lines in the log of the `collector` container, with an `alerte` field (`retard`, `retard-long`, `disque`, `pause`), the run, the number of waiting messages and the age of the oldest. They are not messages of the run: neither the operator nor the dashboard receives them.

These values are the defaults of the binaries. The chart does not expose them yet: the operator builds the Job without overriding them.

## Runs with a stack

A project whose tests need services (a database, a message broker) declares them as a Compose stack. The dashboard reads the
stack in the repository of the project, as listed by the operator, at the head of `main` (`NEXUS_DASHBOARD_STACK_BRANCH` changes it) and joins it, with that commit, to the run request; the operator converts it into the pod of the run. The
operator never reads the repository. A run of a project without repository, or whose repository is on an external forge (`github.com:` or `gitlab.com:`), starts without stack and without clone; the dashboard logs a warning for the external forge.

### The `runtime` section of `.awf/factory.json`

| Key | Content |
|---|---|
| `files` | Compose files, in merge order (override semantics of Compose). Without it, the run has no stack. |
| `include` | Other files the Compose files read, such as `.env`. |
| `profiles` | Compose profiles to activate. A service of another profile is not in the pod. |
| `allow_root` | Services allowed to run as root. Any other service names a non-zero numeric user, or the run is refused. |
| `image` | Image of the agent container: an image derived from `nexus-runner` (or `nexus-runner-flow`) with the tools of the project, in the registry of the cluster (`localhost:32000/<owner>/<name>:<tag>`). Without it, the agent runs `nexus-runner`. An `image` without `files` is an error. |

```json
{
  "runtime": {
    "files": ["compose.yaml", "compose.ci.yaml"],
    "include": [".env"],
    "profiles": ["ci"],
    "allow_root": [],
    "image": "localhost:32000/park/runner-php:3"
  }
}
```

### What the pod of a run with a stack holds

| Container | Kind | Image | Role |
|---|---|---|---|
| `collector` | native sidecar | `nexus-runner` | As in a run without stack. |
| `workspace-clone` | init container | `nexus-runner` | Fetches the commit of the run into the repository volume with the forge account of the project. A failed clone fails the run with the reason `WorkspaceCloneFailed`, without retry. |
| one per service | init container or native sidecar | the image of the service | A service another one waits for with `service_completed_successfully` is an init container; the others are native sidecars, with their `healthcheck` as startup probe. Every service name resolves to `127.0.0.1`. |
| `workspace-push` | native sidecar, last | `nexus-runner` | Waits for the agent to ask once awf is over, then pushes the current branch of the clone under its own name, as a fast-forward, never with force, and writes its report for the agent. It never pushes the default branch of the repository nor a detached HEAD. An agent stopped before it asks leaves the push to the end of the pod. |
| `agent` | main | `runtime.image`, or `nexus-runner` | Runs `awf` in the clone, at `/state/work`. |

The grace of the pod is 120 s, for the push. A failed push does not change the result of the run: its message is the
termination message of the `workspace-push` container.

### Credentials of a project

The clone, the push and the agent read the Secret `nexus-agent-credentials` of the project namespace:

| Key | Read by |
|---|---|
| `anthropic-api-key` | the agent only, as `ANTHROPIC_API_KEY` |
| `claude-code-oauth-token` | the agent only, as `CLAUDE_CODE_OAUTH_TOKEN`: an OAuth token of Claude Code (`claude setup-token`), in place of `anthropic-api-key`. A project holds one of the two. |
| `forge-user`, `forge-token` | `workspace-clone` and `workspace-push`, through a git credential helper; the token is in no argument and no URL |

No service of the stack reads it. The operator writes it when it prepares the project (`nexusadm project create`). The
credential of the model comes from the key of the cluster, the Secret `nexus-model-credential` of `nexus-system`, which
the chart creates empty and keeps across upgrades. Set it once, without writing any Secret by hand:

```
nexusadm model-key set
```

A project without a key of its own receives a copy of that key at its preparation, and before each run with a stack when
the key of the cluster changed. The annotation `nexus.dashboard/model-credential` of its Secret is `cluster`; a key given
with `--api-key` or `--oauth-token` of `project create` or `project credentials` is the key of the project (`project`),
which the key of the cluster never replaces. The operator reads and updates `nexus-model-credential` through the Role
`nexus-operator-model-credential` (get and update on that Secret only).

A run with a stack whose project lacks the Secret, or one of its keys, is refused with the code `credentials_missing`:
its hint names `nexusadm model-key set` for the key of the model and `nexusadm project create <project>` for the forge
account.

### Commands in a service container (`nexus.exec`)

A step that must run a program in a service container calls `nexus-exec <service> -- <program> [arguments...]` (option
`--timeout <duration>`). Each service lists the programs it accepts in the Compose label `nexus.exec`, comma separated:

```yaml
services:
  api:
    image: localhost:32000/park/api:3
    labels:
      nexus.exec: "composer,php,vendor/bin/phpunit"
```

The operator gives each run its own ServiceAccount (`nexus-exec-<run>`), whose Role allows `pods/exec` on the pod of the run
only. The admission policy `nexus-exec-commands` (`files/exec-policy.yaml`) compares each command with the list of the run, the
ConfigMap `nexus-exec-<run>`; a program outside the list, or a container without a list, is refused. On cancellation or timeout,
the program gets SIGTERM, then SIGKILL after 10 s. `nexus-exec` writes one trace line per command on its standard error: pod,
container, account, command, exit code, duration.

### Warnings and refusals

A Compose feature the pod does not carry is left out with a warning that names the service, the feature and the reason. The
dashboard shows the warnings on the screen of the run, with the reason of a failure before `awf`. The feature names are stable:

| Feature | Severity |
|---|---|
| `privileged`, `user.root` (a service may run as root and is not in `allow_root`) | error: the run is refused with `stack_refused` |
| `build`, `ports.published`, `ports.conflict`, `extra_hosts.host-gateway`, `volumes.host-path`, `volumes.external`, `network_mode`, `devices`, `cap_add`, `pid-ipc`, `sysctls`, `ulimits`, `configs-secrets`, `shm_size`, `user.name`, `healthcheck.form`, `interpolation.unset` | warning: the run starts without it |

| Refusal code (HTTP 422) | Cause |
|---|---|
| `stack_invalid` | A file of the stack does not load. |
| `stack_refused` | A service has a finding of the error severity. |
| `stack_unsupported` | The engine of the operator does not run stacks (the Docker engine). |
| `credentials_missing` | The Secret `nexus-agent-credentials` is missing or incomplete: set the key of the cluster with `nexusadm model-key set`, or prepare the project again. |
| `image_missing` | `runtime.image` is not in the registry of the cluster. |
| `image_outside_registry` | `runtime.image` names another registry than the one of the cluster (`operator.registry`). |

The image check needs `operator.registry` (see [Configure](#configure)); without it, the operator does not check the image.

## Uninstall

`helm uninstall nexus -n nexus-system` keeps the `nexus-forge` namespace, the volumes of Forgejo and the dashboard, and the generated secrets (`forgejo-admin`, `forgejo-forge`, `nexus-dashboard-clone`, `nexus-operator-token-key`, `nexus-operator-api-token`, `grafana-admin`). It also keeps `forgejo-bootstrap`, the API token of the bootstrap Job, which carries `helm.sh/resource-policy: keep`, and `oauth2-proxy` in `nexus-system`, created by hand (see [Single sign-on](#single-sign-on)). A new installation under the same release name picks them up. To erase everything, delete them by hand.

## Configure

The keys of `values.yaml` are commented. The most useful ones:

| Key | Role |
|---|---|
| `domain` | Domain of the public services (`kube.home`) |
| `ingress.className`, `ingress.annotations`, `ingress.tls.clusterIssuer` | Ingress class, shared annotations, issuer of the Ingress certificates (`nexus-ca`) |
| `images.registry`, `images.owner`, `images.tag` | Registry (`forgejo.<domain>` by default), owner and version of the images |
| `kueue.cpu`, `kueue.memory` | Global ceiling of the runs |
| `operator.registry.name`, `operator.registry.url` | Registry where the nodes pull the image a project declares in `runtime.image` (`localhost:32000`) and its address inside the cluster (`http://registry.container-registry.svc:5000`). The operator refuses a run whose image is missing from it. Empty: no check |
| `rbac.createClusterObjects` | `false` when an administrator created the cluster-scoped objects (see [Install with access limited to some namespaces](#install-with-access-limited-to-some-namespaces)) |
| `forge.ssh.enabled` | The Service `forgejo-ssh` and the SSH env of Forgejo |
| `forge.ssh.nodePort` | Node port of `forgejo-ssh` (`30022`), kept pinned when `forge.ssh.loadBalancerIP` is set |
| `forge.ssh.loadBalancerIP` | MetalLB address of `forgejo-ssh` on port 22. Empty: `NodePort` only |
| `observability.enabled` | `false` removes kube-prometheus-stack, Loki, Tempo and Alloy |
| `kube-prometheus-stack.*`, `loki.*`, `tempo.*`, `alloy.*` | Values of the subcharts |

To render the chart without a cluster: `helm template awf deploy/helm/nexus-factory -n nexus-system --api-versions cert-manager.io/v1 --api-versions kueue.x-k8s.io/v1beta2`.

## RBAC

The chart creates cluster-scoped objects: the operator `ClusterRole` and `ClusterRoleBinding`, the Prometheus binding, the `ClusterIssuer`, the `ResourceFlavor`, the `ClusterQueue`, and the `ValidatingAdmissionPolicy` of `nexus-exec` with its binding (`files/exec-policy.yaml`). `rbac.createClusterObjects: false` removes them from the rendering; `deploy/cluster-objects.yaml` holds the same objects for an administrator.

- **Operator**: `nexus-operator` ClusterRole (read on `workflowruns`, their status, `namespaces`, `jobs`, `pods`, `configmaps` and `persistentvolumeclaims`, plus `leases`), with no access to Secrets. It also holds `get`, `list` and `create` on `projects` of `nexus.dashboard`: the operator creates the `Project` resource of a project when it prepares it, and lists these resources for `GET /v1/projects`. It has no `watch`, `update` nor `delete` on them. `deploy/cluster-objects.yaml` holds the same rule. The `nexus-operator-events` Role lets it create and patch `events` in the release namespace, for the events of its leader election; the chart installs it whatever `rbac.createClusterObjects`. The rights on Secrets, ConfigMaps, Jobs (write) and `PersistentVolumeClaim` (the log volume of each run) are in the Role that `new-project.sh` creates in each project namespace.
- **Dashboard**: no Kubernetes right, no service account token mounted. It reads the list of projects and their repositories from the operator (`GET /v1/projects`, with the token of the runs), once at start and at each refresh (`NEXUS_DASHBOARD_REFRESH`, one minute by default), and follows the pull requests of the repositories of the cluster Forgejo in that list. The chart has no value that lists repositories.
- **Bootstrap Job**: in `nexus-forge`, `get` on the Secrets `forgejo-admin` and `forgejo-runner`, `get` and `patch` on the Secret `forgejo-bootstrap`, and `pods/exec` in the Forgejo pod; in `nexus-system`, `get` and `patch` on the Secrets `forgejo-forge` and `nexus-dashboard-clone` and on the dashboard Deployment.
- **Prometheus**: the `nexus-prometheus` account receives the `kueue-metrics-reader` ClusterRole of Kueue.

## Known limits

- **Run traces**: the `nexus-egress` network policy of the project namespaces opens only DNS, the gRPC port of the operator, the HTTP port of Forgejo and the public Internet on port 443. A run cannot send its traces to Tempo (`tempo.<namespace>.svc:4317`) until `provision.go` adds this egress rule.
- **ntfy and Mercure** are not deployed: without them, the link of a request is written in the log and the page is refreshed by hand.
- **`awf-exec`** (prototype on the `feat/exec-prototype` branch) is not in this chart.
- **Logs**: Alloy reads the logs through the Kubernetes API, one Alloy per node for the pods of its node. The logs of a pod deleted before they are read are lost.
- **Kueue certificate**: Prometheus does not verify its self-signed certificate (`insecureSkipVerify`).
