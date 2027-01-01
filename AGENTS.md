# tryxds

Try xDS is a local tool used for exploration of Envoy proxy functionality in service mesh context.

It has the following components:

- ControlPlane: xDS control plane server written in Go which allows dynamic configuration of Envoy sidecar instances

- MeshedApp: an demo application which has a couple of http endpoints which respond directly, and a couple of them which call out to different instances of the same app. All traffic (in and out) is proxied via Envoy sidecar on localhost.

- UI: A web UI which:
  - allows live view of service mesh topology in a simulated two datacenter setup
  - shows telemetry for all the involved apps and sidecars
  - allows to reconfigure complete mesh or particular instances. e.g.:
    - enforce request deadline in the mesh
    - introduce latency or certain request failure rate
    - change load balancing algorithms and parameters
    - introduce bias for instances in local datacenter
    - add or remove instances at different locations

## Keep this file up to date

Update this file in the same change as the code whenever something it describes changes: features, what is not built yet, how to run and test, layout, how things work, or a pitfall worth knowing. Correct or remove what is no longer true instead of only adding to it.

## Restart the mesh after changes

After every change to the code, the UI or the Docker files, once the checks pass, run `docker compose up --build -d` so that the running mesh is the current version. Then check that all instances are ready at http://localhost:8090. A restart loses settings, faults of single instances and added instances: read them from `GET /api/mesh` before, and put them back through the API after. Changes to documentation alone need no restart.

## Status

Live view:

- topology, and telemetry of sidecars and apps
- a summary of the whole mesh with the last two minutes, which the browser keeps, so reloading the page clears it
- the xDS updates sent to each sidecar, with its answer and a diff
- each Envoy's config dump

Can be changed from the UI while the mesh runs:

- generated traffic, the request deadline, and whether the time left is passed on
- load balancing: round robin, random, by user (ring hash), least request with best of 2 or full scan; share of calls that stay in the datacenter; warm-up of new instances
- subsets: rules that send a share of the calls to a service, or those with certain headers, to instances with certain properties. "Prefer own datacenter" fills in rules that keep 95% of calls local and send 5% to the other datacenter, to see that it works
- properties of an instance, such as `disk=ssd`, for these rules
- retries with a timeout per attempt, ejection of failing instances (outlier detection), limits on concurrent requests and retries (circuit breakers), or a retry budget
- canary: a share of calls to v2 of one service, only copies of them (mirroring), users who always get v2, retries on the other version
- added latency and failures, for the whole mesh or one instance
- capacity of one service: how long requests keep it busy, how many it works on at a time, how many wait
- instances: add or remove in either datacenter, as v1 or v2

The Retry storm page replays an incident with a fixed script and compares protections against it, either limits on retries or ways to respect deadlines (`internal/incident`). `cmd/experiment` repeats the same runs and writes CSV.

The UI can also send a single request, show which instances answered it, choose them with a `dtab-local` header, and add `x-` headers that subset rules look at.

Everything except faults and properties is mesh-wide. Settings, properties and added instances are kept in memory and are lost on restart.

## Run

Needs only Docker.

- Start: `docker compose up --build`, then open http://localhost:8090
- Stop: Ctrl-C or `docker compose down`. The control plane removes the instances it started. If it was killed, the next start removes them.
- Repeat the retry storm with each protection, with the mesh running: `docker compose exec -T controlplane /experiment -compare retries -repeats 3 > runs.csv`, or with `-compare deadlines`. A run takes about 80 seconds, and a comparison has 4 protections. The comparison is printed at the end.
- Go checks: `go vet ./... && go test ./...`
- UI: `cd ui && npm install && npm run build`. `npm run dev` serves the UI with live reload and uses the control plane on port 8090.

## Layout

- `cmd/controlplane`: starts everything and cleans up on exit
- `cmd/experiment`: replays the incident through the API and compares the runs
- `cmd/meshedapp`: the demo app. `pool.go` limits how much work it can do. `/hello` and `/work?ms=` answer directly, `/call/{service}` and `/chain?via=a,b` call other services
- `internal/mesh`: services, datacenters, replica counts, ports, settings and their limits. Start here to change the mesh
- `internal/xds`: mesh state to Envoy resources, the ADS server, the history of updates, and the sidecar bootstrap
- `internal/fleet`: adds and removes instances without failing requests
- `internal/apps`: sends the apps their capacity when it changes
- `internal/incident`: the script of the retry storm, its measurements, and the summary of a run
- `internal/docker`: runs instances as containers
- `internal/telemetry`: scrapes sidecars and apps, computes rates
- `internal/traffic`: load generator, and single requests sent from the UI
- `internal/api`: JSON API (routes are listed at `New`) and UI files
- `ui`: React, TypeScript, Vite. All styles are in `src/styles.css`, with the colours for light and dark at the top. The topology is laid out in pixels for the width it gets (constants at the top of `src/Topology.tsx`)

## How it works

- Compose runs only the control plane, which has the Docker socket mounted and publishes its port on 127.0.0.1 only. It starts two containers per instance: the app, and Envoy in the app's network namespace, so the two share localhost as in a Kubernetes pod. All programs are in one image.
- The control plane labels both containers of an instance with the Compose project and the instance's service, so Docker tools group them under `frontend`, `orders` and `inventory`. `docker compose ps` lists only the control plane; use `docker ps --filter label=tryxds.instance` for the instances.
- Requests go frontend → orders → inventory. The app listens on loopback only, so inbound traffic must pass its sidecar on port 15006. The app calls others through 127.0.0.1:15001, where the sidecar routes by Host header.
- Exceptions to "all traffic goes through Envoy": the control plane reads Envoy's admin port (15000), and reads and sets the app's telemetry port (9090), directly, so that this does not show up in the telemetry.
- An instance is `starting`, `ready` or `stopping`. It has its configuration from the start, as Envoy does not report ready without, but it is in the endpoints only while ready. A removed one gets 5 seconds to finish its requests. Numbers in IDs are not used again.
- Datacenter share: at 0, all instances of a service are treated alike. From 1 to 99, locality weights choose the datacenter first and then the algorithm chooses in it. At 100, other datacenters have a lower priority and get calls only if no local instance is healthy. Endpoints therefore differ by the caller's datacenter.
- Requests carry an `x-user` header with one of 100 users, which the app passes on. Ring hash goes by it.
- Ejection counts failures in a row, including attempts that timed out, per caller. At most half of the instances of a service's version are ejected, so a single v2 instance never is.
- Least request takes the less busy of two random picks, or of all instances with full scan. It steers around slow instances, because those have more requests in progress. With two instances, only full scan avoids picking the slow one twice. Each sidecar knows only its own requests, so the effect grows with traffic.
- Each version of a service has its own cluster and endpoints, such as `orders-v1` and `orders-v2`, also while it has no instances. The outbound route chooses the version, so every canary change is only an RDS update. v2 gets nothing that the canary settings do not send it. Frontend has no v2, because the load generator calls it directly.
- v2 runs the same program as v1. Give its instances faults to make it behave differently.
- The route for canary users comes before the one with the weights, because the first match counts. These users get v2 even when the others only have their calls copied.
- `dtab-local: /s/orders => /i/orders-east-1; /s/inventory => /i/inventory-west-1` sends calls to these services to exactly these instances, of any version and whatever the canary says. The app passes the header on. Only this form of dtab is supported, with one rule per service. A wrong header gets 400 from the first sidecar; an instance that is missing, not ready or ejected gets 503. Retries stay at the chosen instance.
- For that, endpoints are labelled with their instance's ID. An outbound route for requests with the header makes a filter (`header_to_metadata`) copy the ID to the request's metadata, and the subset load balancer, which wraps the configured algorithm in every service cluster, then considers only that endpoint (`internal/xds/dtab.go`). The routes know no instances, so adding or removing one changes only endpoints.
- IDs of v2 instances contain the version, as in `orders-v2-east-1`. The route for the header picks the version's cluster by that.
- Subset rules (`internal/xds/subsets.go`) are routes between those for `dtab-local` and the canary ones. They name the labels an endpoint must have, and the subset load balancer considers only those. It must know every combination of label names in advance, so a rule with a new combination changes the clusters; other edits change only routes.
- Every instance has the properties `instance`, `dc`, `version` and `location`. `location` is `local` or `remote` as the caller sees it, so one rule serves both datacenters. `version` is not a label: it chooses the cluster. Without it, the canary settings choose the version and the rule an instance in it.
- The first rule that applies to a call counts. A share is one of all calls the rule's headers match, and what is left goes to the next rule. If an earlier rule asks for headers that a later one does not, the later one gets less of the calls with these headers.
- Generated requests have `x-tier: gold` for 20 of the 100 users, and `free` for the others. The app passes on all `x-` headers except Envoy's own and `x-forwarded-`.
- The deadline applies to the whole mesh. Faults are mesh-wide, or replaced as a whole for one instance, and are injected by the sidecar of the instance receiving the request.
- A service with limited capacity has workers and a queue per instance. Times are spread log-normally between a median and a p99. Other services take 5 to 20 ms and have no limit. Added latency (a fault) happens in the sidecar and uses no capacity, so it cannot overload anything.
- Work is finished even if the caller gave up, as in an application that does not notice, unless "Stop when the caller gives up" is set. The wasted capacity is what keeps a retry storm going: with the setting, even unlimited retries do not cause one that lasts.
- Generated requests arrive at random, as from independent users, so there are short bursts.
- The incident saves the settings and overrides, sets its own, and restores them at the end. Changes to the mesh get 409 while it runs, and it needs exactly the initial instances, as the script is tuned to their capacity. Each run first waits until inventory has nothing left to do. Results are kept in memory.
- The incident measures requests where they are generated, and calls and waste in the inventory apps, every second. A second is shown only once all its requests must have been answered.

- Every sidecar has its own version number per configuration type, which goes up only when the content changes, so a change is sent only to the sidecars and types it affects. The last 500 updates are kept in memory.

- Retries cover calls to one chosen service. With the same timeout at every hop, an outer call would time out before the inner one could be retried. The deadline covers all attempts together.

## Things to know before changing it

- Full scan and retries work against each other. After a timed out attempt the slow instance looks idle, so full scan picks it again and `previous_hosts` cannot prevent that. Measured with 400 ms added to one inventory instance, 100 ms per attempt and 100 requests/s: full scan failed about 4% of calls with 1 retry and none with 3. With 1 retry, best of 2 failed at most 0.1% and round robin none.
- A retry stays with the version chosen first, so ordinary retries do not help against a broken v2. "Retry on the other version" sets `refresh_cluster_on_retry`. Envoy's API docs do not list weighted clusters for it, but `weighted_cluster_specifier.cc` in v1.40.2 supports them. It works both ways: with 5% to v2 and one of two v1 instances failing, v2 got about half of all calls.
- The subset load balancer ignores datacenter weights unless `locality_weight_aware` is set.
- "Use any instance if none fits" uses the subset load balancer's metadata fallback list, whose second entry is empty. The usual fallback policy helps only if no instance has the labels: with all of them ejected, calls failed. It stays within the version.
- Instances that fail but are not ejected still fit a rule, and retries use the same rule. So with 5% to a broken remote datacenter, 5% of calls fail, with or without retries, unless ejection is on. Ejection in turn stops the remote calls until it ends.
- Envoy uses one random number per request for the shares of routes, canary weights and mirroring. Shares of subset rules are in millionths and the others in hundredths, so they use different digits. With the same unit, the 5% would all go to the same version.
- Service clusters have Envoy's panic mode off (`healthy_panic_threshold: 0`). With it, a chosen instance would still get requests after its ejection.
- Envoy rejects regexes with a program size over 100. The sidecar bootstrap raises that to 2000 for the `dtab-local` routes and for long lists of canary users.
- Calls to a version without ready instances fail. Envoy does not use the other version instead. Mirrored calls fail unnoticed.
- A retry budget replaces the fixed limit on retries. Envoy always allows 3 retries at a time under it by default, which at the traffic here is more than the budget itself. `min_retry_concurrency` is therefore set to 1.
- Envoy allows 3 retries at a time per cluster by default (circuit breaker). The limits in the UI start at Envoy's defaults.
- Calls over the request limit are counted in `upstream_rq_active_overflow`, not `upstream_rq_pending_overflow`.
- Ejection goes by what a caller sees. An instance that only passes on failures of a service it calls can be ejected as well, which is easiest to see with 100% local calls.
- Calls cancelled because the caller's deadline passed do not count for ejection. A timeout per attempt does.
- After a rejected update, Envoy's next request names the version it still uses, and go-control-plane would answer by sending the rejected one again, endlessly. `internal/xds/server.go` prevents that by changing the version in the request.
- Put anything the UI can change in route configuration (RDS), clusters or endpoints, not in listeners. After a listener change, open connections keep the old settings until they drain.
- When clusters change, endpoints must be sent again even if they are the same, or Envoy waits before using the changed cluster. `setVersions` does this, so the xDS page shows endpoint updates that changed nothing. They can still arrive too early when clusters change twice within milliseconds. Envoy then uses the endpoints it has after `initial_fetch_timeout`, set to 1 second instead of the default 15.
- A changed cluster starts its per-instance request counters again from 0. Telemetry allows for that. It also forgets ejections, and all instances warm up again, at the same pace. Most settings change clusters; the deadline, retries and faults change only routes, and another share between 1 and 99 only endpoints.
- The inbound deadline is `max_stream_duration`, not the route `timeout`, because a route timeout does not count injected delay. Set route timeouts explicitly: leaving one out means 15 seconds.
- With "Pass on the time left", a sidecar tells the next one and its app how long the caller waits (`x-envoy-expected-rq-timeout-ms`; with retries, for that attempt). The app takes off the time it used and gives the rest to its own sidecar (`x-envoy-upstream-rq-timeout-ms`). An app with limited capacity turns a request down with 504 if its turn comes with less time left than the median of its work. Requests it accepts are finished either way.
- Envoy removes those headers from requests it does not take for internal. Therefore the listeners have `use_remote_address` and `internal_address_config`.
- Without passing it on, the receiving sidecar drops the header. Removing it on the sending side does not work: the router adds it again to retries, and that alone ended the retry storm.
- Without the time left, each sidecar applies the full deadline anew. In practice the first instance's deadline ends the request, and the cancellation travels down the chain.
- Envoy counts cancelled calls in `rq_total` but in neither `rq_success` nor `rq_error`. Telemetry treats them as errors.
