# Look up available parameters first (optional but recommended).
data "coreweave_inference_deployment_parameters" "deploy_params" {}

resource "coreweave_inference_deployment" "example" {
  name        = "my-llm"
  gateway_ids = [tolist(data.coreweave_inference_deployment_parameters.deploy_params.gateway_ids)[0]]

  runtime = {
    engine  = "vllm"
    version = "0.8.5"
    engine_config = {
      "max-model-len" = "8192"
    }
    engine_env = {
      VLLM_USE_FLASHINFER_MOE_FP4 = "0"
    }
  }

  resources = {
    instance_type = "H100_80GB_SXM5"
    gpu_count     = 1
  }

  model = {
    name   = "meta-llama/Llama-3.1-8B"
    bucket = "my-model-bucket"
    path   = "models/llama-3.1-8b"
  }

  autoscaling = {
    min              = 1
    max              = 4
    priority         = 100
    capacity_classes = ["CAPACITY_CLASS_RESERVED", "CAPACITY_CLASS_PREEMPTIBLE"]
    concurrency      = 16
  }

  # For staged serving, replace runtime, resources and autoscaling above with
  # the following configuration. Omit pd. Remove prefill for aggregated serving.
  # runtime = { engine = "dynamo-vllm" }
  # stages = {
  #   priority = 100
  #   decode = {
  #     resources     = { instance_type = "gb300-4x-e", gpu_count = 4 }
  #     autoscaling   = { min = 1, max = 4, concurrency = 16 }
  #     engine_config = { "max-model-len" = "8192" }
  #   }
  #   prefill = {
  #     resources     = { instance_type = "gb300-4x-e", gpu_count = 2 }
  #     autoscaling   = { min = 1, max = 8, concurrency = 8 }
  #     engine_config = { "max-model-len" = "8192" }
  #   }
  # }

  traffic = {
    weight = 100
  }

  # To enable checkpoint hot-loading on a supported Dynamo runtime, configure
  # this immutable object at creation. Changes require deployment replacement.
  # hot_load = {
  #   bucket          = "my-checkpoint-bucket"
  #   path_prefix     = "runs/my-model"
  #   transition_mode = "TRANSITION_MODE_ASYNC"
  # }

  # Optional: restrict external destinations. Platform-blocked destinations
  # remain blocked in every mode. Omitting this object defaults to MODE_OPEN.
  # egress = {
  #   mode                          = "MODE_ALLOW_LIST"
  #   allowed_destination_ip_ranges = ["203.0.113.0/24", "2001:db8::/32"]
  # }
}
