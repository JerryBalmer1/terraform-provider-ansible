# 01: Does Terraform core cap a provider response at 4 MB?

Up: [Experiments](README.md)

**Answer: no.** Terraform 1.16.7 and 1.17.1 accept a 64 MiB string in a data source read, a resource create, a state refresh and a single action progress message. Every size tested passed every step.

## Setup

| Item | Version |
|---|---|
| Terraform | 1.16.7 (latest 1.16 patch, from `releases.hashicorp.com`, SHA256 `b22dfa64a9530c9b7774f840d98e9bfadc1ae33b1bd2083ffa976828c46e542c` checked against `terraform_1.16.7_SHA256SUMS`) and 1.17.1 |
| Provider | throwaway, [01-response-size/provider/main.go](01-response-size/provider/main.go): terraform-plugin-framework v1.19.0, terraform-plugin-go v0.31.0, protocol 6 |
| Host | Windows 11 amd64, Go 1.27, pwsh 7 |
| Install | `dev_overrides` in a scratch CLI config (`TF_CLI_CONFIG_FILE`) |

The provider has three types, each producing `size` bytes of `a`:

- `data "exp01_blob"`: `data` computed in `ReadDataSource` (read at plan).
- `resource "exp01_blob"`: `data` computed in `Create`; `Read` echoes the prior state, so a refresh sends the blob to the provider and back.
- `action "exp01_progress"`: one `SendProgress` message of `size` bytes.

## Command

```powershell
./docs/experiments/01-response-size/run.ps1 -Terraform <tf1.16.7>\terraform.exe, <tf1.17.1>\terraform.exe -WorkRoot $env:TEMP\exp01
```

For each size the script runs, in a fresh directory:

| Step | Command | What crosses the gRPC boundary |
|---|---|---|
| ds | `terraform plan -target=data.exp01_blob.d` | ReadDataSource response (N bytes) |
| apply | `terraform apply -auto-approve -target=exp01_blob.r` | ApplyResourceChange response, then state file write |
| refresh | `terraform plan -target=exp01_blob.r -detailed-exitcode` | state file read, ReadResource request and response (N bytes each) |
| action | `terraform apply -auto-approve -invoke=action.exp01_progress.p` | one InvokeAction progress event (N bytes), printed to the console |
| destroy | `terraform destroy -auto-approve` | prior state in the plan |

Sizes are MiB × 1,048,576, rounded: 1 = 1048576, 2 = 2097152, 3.9 = 4089446, 4 = 4194304, 4.1 = 4299162, 8 = 8388608, 16 = 16777216, 64 = 67108864 bytes.

## Results

Every cell is exit code 0 on both versions. `refresh` reported "No changes" (exit 0 under `-detailed-exitcode`), so the echoed blob round-tripped intact. State file size after apply and wall time on 1.17.1:

| MiB | bytes | state file bytes | ds s | apply s | refresh s | action s (console log bytes) |
|---|---|---|---|---|---|---|
| 1 | 1048576 | 1049168 | 0.7 | 1.1 | 0.9 | 1.0 (1049633) |
| 2 | 2097152 | 2097744 | 0.4 | 0.9 | 0.9 | 0.5 (2098209) |
| 3.9 | 4089446 | 4090038 | 0.3 | 0.8 | 1.2 | 1.3 (4090503) |
| 4 | 4194304 | 4194896 | 0.5 | 0.7 | 0.9 | 1.2 (4195361) |
| 4.1 | 4299162 | 4299754 | 0.4 | 0.8 | 1.3 | 0.9 (4300219) |
| 8 | 8388608 | 8389200 | 1.2 | 1.5 | 3.0 | 3.4 (8389719) |
| 16 | 16777216 | 16777809 | 0.6 | 2.1 | 3.0 | 2.5 (16778274) |
| 64 | 67108864 | 67109457 | 1.4 | 9.0 | 16.3 | 10.7 (67109976) |

1.16.7 gave the same results (64 MiB: apply 10.4 s, refresh 23 s, action 13.6 s, destroy 40.5 s). The action's whole N-byte message reached the console in one line (`Action action.exp01_progress.p (triggered by CLI): aaaa...`).

## Where the real limits are (from source, not measured)

- Provider side: terraform-plugin-go v0.31.0 `tf6server` sets `grpc.MaxRecvMsgSize` and `grpc.MaxSendMsgSize` to `grpcMaxMessageSize = 256 << 20` (256 MiB) (`tfprotov6/tf6server/server.go`, lines 89 and 286-287).
- Terraform side: go-plugin v1.7.0's gRPC client dials with `grpc.MaxCallRecvMsgSize(math.MaxInt32)` (`grpc_client.go` line 40). That is the go-plugin the provider links; I did not read which go-plugin Terraform 1.16/1.17 vendor.

I did not test above 64 MiB. The machine had about 0.9 GB of free RAM while other work ran, and a 256 MiB+ probe needs several copies of the payload in both processes. **I don't know** the exact failure mode past 256 MiB; the source says the provider's gRPC server would refuse to send it.

## Conclusion

There is no 4 MB cap on provider responses in Terraform 1.16.7 or 1.17.1: data source reads (plan), resource applies, state refresh and action progress messages all carried 64 MiB without error. The old 4 MB worry is a gRPC default that terraform-plugin-go and go-plugin override; the practical ceiling for us is the provider's 256 MiB gRPC limit (from source) and, long before that, time and memory (64 MiB already costs 10-40 s per step). `data "ansible_run"` should still bound what it returns (events filtered, artifacts by reference), for speed and plan readability rather than a protocol limit, and progress messages should stay batched per task as the research recommends.
