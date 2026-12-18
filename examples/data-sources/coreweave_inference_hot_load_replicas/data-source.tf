data "coreweave_inference_hot_load_replicas" "example" {
  hot_load_id = coreweave_inference_hot_load.example.id
}

output "replica_status" {
  value = data.coreweave_inference_hot_load_replicas.example.replicas
}
