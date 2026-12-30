ui = false
disable_mlock = true
api_addr = "https://mcm-openbao.mcm.svc:8200"
storage "postgresql" {
  max_parallel = 8
  max_connect_retries = 0
}
seal "static" {
  current_key_id = "mcm-seal-1"
  current_key = "file:///run/bao/seal/key"
}
listener "tcp" {
  address = "0.0.0.0:8200"
  tls_cert_file = "/run/bao/tls/tls.crt"
  tls_key_file = "/run/bao/tls/tls.key"
}
