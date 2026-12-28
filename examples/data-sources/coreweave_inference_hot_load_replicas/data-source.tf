variable "deployment_id" {
  type        = string
  description = "UUID of a deployment created with hot_load enabled."
}

# Upload the snapshot to the deployment's checkpoint bucket/prefix first.
# Apply submits the operation; refresh observes progress without waiting.
resource "coreweave_inference_hot_load" "example" {
  deployment_id       = var.deployment_id
  identity            = "step1"
  type                = "SNAPSHOT_TYPE_FULL"
  prompt_cache_policy = "PROMPT_CACHE_POLICY_PRESERVE"
}

data "coreweave_inference_hot_load_replicas" "example" {
  hot_load_id = coreweave_inference_hot_load.example.id
}

output "replica_status" {
  value = data.coreweave_inference_hot_load_replicas.example.replicas
}
