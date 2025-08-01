#!/bin/bash

set -e

# Configuration
NAMESPACE="vduse-system"
SERVICE_NAME="vduse-labeler"
SECRET_NAME="vduse-labeler-certs"
WEBHOOK_NAME="vduse-labeler"

echo "Generating TLS certificates for VDUSE labeling webhook..."

# Create temporary directory for certificates
CERT_DIR=$(mktemp -d)
trap "rm -rf ${CERT_DIR}" EXIT

cd "${CERT_DIR}"

# Generate CA private key
openssl genrsa -out ca.key 2048

# Generate CA certificate
openssl req -new -x509 -days 365 -key ca.key -out ca.crt -subj "/CN=vduse-labeler-ca"

# Generate server private key
openssl genrsa -out tls.key 2048

# Create certificate signing request config
cat > csr.conf <<EOF
[req]
default_bits = 2048
prompt = no
distinguished_name = dn
req_extensions = v3_req

[dn]
CN = ${SERVICE_NAME}.${NAMESPACE}.svc

[v3_req]
basicConstraints = CA:FALSE
keyUsage = nonRepudiation, digitalSignature, keyEncipherment
subjectAltName = @alt_names

[alt_names]
DNS.1 = ${SERVICE_NAME}
DNS.2 = ${SERVICE_NAME}.${NAMESPACE}
DNS.3 = ${SERVICE_NAME}.${NAMESPACE}.svc
DNS.4 = ${SERVICE_NAME}.${NAMESPACE}.svc.cluster.local
EOF

# Generate certificate signing request
openssl req -new -key tls.key -out tls.csr -config csr.conf

# Generate server certificate signed by CA
openssl x509 -req -in tls.csr -CA ca.crt -CAkey ca.key -CAcreateserial -out tls.crt -days 365 -extensions v3_req -extfile csr.conf

echo "Certificates generated successfully"

# Base64 encode certificates for Kubernetes
TLS_CRT_B64=$(base64 < tls.crt | tr -d '\n')
TLS_KEY_B64=$(base64 < tls.key | tr -d '\n')
CA_BUNDLE_B64=$(base64 < ca.crt | tr -d '\n')

echo "Creating/updating Kubernetes secret..."

# Create or update the secret
kubectl create secret tls "${SECRET_NAME}" \
    --cert=tls.crt \
    --key=tls.key \
    --namespace="${NAMESPACE}" \
    --dry-run=client -o yaml | kubectl apply -f -

echo "Updating MutatingAdmissionWebhook with CA bundle..."

# Update the webhook configuration with the CA bundle
kubectl patch mutatingwebhookconfiguration "${WEBHOOK_NAME}" \
    --type='json' \
    -p="[{'op': 'replace', 'path': '/webhooks/0/clientConfig/caBundle', 'value': '${CA_BUNDLE_B64}'}]"

echo "Certificate setup completed successfully!"
echo ""
echo "IMPORTANT: The labeler deployment needs to be restarted to pick up the new certificates."
echo "Use 'kubectl rollout restart deployment/vduse-labeler -n vduse-system' or"
echo "run 'make generate-webhook-certs' instead (which includes the restart)."
echo ""
echo "CA Certificate:"
cat ca.crt
echo ""
echo "Server Certificate:"
openssl x509 -in tls.crt -text -noout | grep -A 2 "Subject:"
echo ""
echo "Certificate SAN:"
openssl x509 -in tls.crt -text -noout | grep -A 1 "Subject Alternative Name" 