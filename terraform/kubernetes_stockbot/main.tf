locals {
  name  = "stockbot"
  image = var.docker_image != null ? var.docker_image : "${data.terraform_remote_state.ecr_repo.outputs.discord_bots_repo.repository_url}:${local.name}-1.1.16-SNAPSHOT-ab8ea54"
}

resource "kubernetes_deployment_v1" "stockbot" {
  metadata {
    name      = "stockbot"
    namespace = data.terraform_remote_state.kubernetes_cluster.outputs.discordbots.namespace.metadata.0.name
    labels = {
      app = local.name
    }
  }
  spec {
    strategy {
      type = "Recreate"
    }
    selector {
      match_labels = {
        app = local.name
      }
    }
    template {

      metadata {
        annotations = {
          "vault.hashicorp.com/agent-inject" = "true"
          "vault.hashicorp.com/role"         = "internal-app"
          "vault.hashicorp.com/aws-role"     = data.terraform_remote_state.iam_role.outputs.iam.stockbot_role.name
          "cache.spicedelver.me/cmtemplate"  = "vault-aws-agent"
        }
        labels = {
          app = local.name
        }
      }
      spec {

        image_pull_secrets {
          name = data.terraform_remote_state.kubernetes_cluster.outputs.discordbots.secret_name
        }
        container {
          image = local.image
          name  = local.name
          env {
            name  = "AWS_REGION"
            value = data.aws_region.current.name
          }
          env {
            name  = "AWS_SHARED_CREDENTIALS_FILE"
            value = "/vault/secrets/aws/credentials"
          }
          env {
            name  = "AWS_PARAMETER_NAME"
            value = "/discord_tokens/${local.name}"
          }
          env {
            name  = "ADMIN_USER_ID"
            value = "134337759446958081"
          }
          env {
            name  = "DUCKDB_PATH"
            value = "/duckdb"
          }
          # Read-only DuckDB server (quack) for outside tools; reach it with
          # `kubectl port-forward`. The token (16+ characters) is read from SSM.
          env {
            name  = "QUACK_LISTEN"
            value = "quack:0.0.0.0:9494"
          }
          env {
            name  = "QUACK_TOKEN_PARAMETER"
            value = "/${local.name}/quack_token"
          }
          port {
            container_port = 8080
            name           = "router"
          }
          port {
            container_port = 9494
            name           = "quack"
          }
          volume_mount {
            name       = data.terraform_remote_state.kubernetes.outputs.persistent_volume_claim.metadata.0.name
            mount_path = "/duckdb"
          }

        }
        volume {
          name = data.terraform_remote_state.kubernetes.outputs.persistent_volume_claim.metadata.0.name
          persistent_volume_claim {
            claim_name = data.terraform_remote_state.kubernetes.outputs.persistent_volume_claim.metadata.0.name
          }
        }
      }
    }
  }
}
