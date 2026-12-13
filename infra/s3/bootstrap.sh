#!/bin/sh
set -eu

case "$S3_BUCKET" in
    messenger-attachments) ;;
    *) echo 'unsupported S3_BUCKET in bootstrap' >&2; exit 1 ;;
esac

rc=/usr/bin/rc
endpoint=https://s3:9000
root_key=$(cat /run/secrets/rustfs_root_access_key)
root_secret=$(cat /run/secrets/rustfs_root_secret_key)

"$rc" alias set root "$endpoint" "$root_key" "$root_secret" \
    --region "$S3_REGION" --bucket-lookup path >/dev/null
"$rc" bucket create "root/$S3_BUCKET" --ignore-existing
"$rc" bucket anonymous set private "root/$S3_BUCKET"

provision_identity() {
    role=$1
    prefix=$2
    policy="messenger-attachments-$role-v1"
    access=$(cat "/run/secrets/${prefix}_access_key_id")
    secret=$(cat "/run/secrets/${prefix}_secret_access_key")
    if [ -z "$access" ] || [ -z "$secret" ] || [ "$access" = "$root_key" ]; then
        echo "invalid RustFS credentials for $role" >&2
        exit 1
    fi
    "$rc" admin policy create root/ "$policy" /tmp/scoped-policy.json >/dev/null
    if ! "$rc" admin user info root/ "$access" >/dev/null 2>&1; then
        "$rc" admin user add root/ "$access" "$secret" >/dev/null
    fi
    "$rc" admin policy attach root/ "$policy" --user "$access" >/dev/null
}

cat > /tmp/scoped-policy.json <<EOF
{"Version":"2012-10-17","Statement":[
  {"Effect":"Allow","Action":["s3:ListBucket","s3:GetBucketLocation"],"Resource":"arn:aws:s3:::$S3_BUCKET"},
  {"Effect":"Allow","Action":["s3:GetObject","s3:PutObject","s3:DeleteObject"],"Resource":"arn:aws:s3:::$S3_BUCKET/staging/*"},
  {"Effect":"Allow","Action":"s3:GetObject","Resource":["arn:aws:s3:::$S3_BUCKET/results/*","arn:aws:s3:::$S3_BUCKET/attachments/*"]}
]}
EOF
provision_identity api s3
"$rc" alias set app "$endpoint" "$(cat /run/secrets/s3_access_key_id)" "$(cat /run/secrets/s3_secret_access_key)" \
    --region "$S3_REGION" --bucket-lookup path >/dev/null
"$rc" bucket list "app/$S3_BUCKET" >/dev/null

cat > /tmp/scoped-policy.json <<EOF
{"Version":"2012-10-17","Statement":[
  {"Effect":"Allow","Action":"s3:GetBucketLocation","Resource":"arn:aws:s3:::$S3_BUCKET"},
  {"Effect":"Allow","Action":"s3:GetObject","Resource":["arn:aws:s3:::$S3_BUCKET/staging/*","arn:aws:s3:::$S3_BUCKET/attachments/*","arn:aws:s3:::$S3_BUCKET/results/*"]},
  {"Effect":"Allow","Action":"s3:PutObject","Resource":"arn:aws:s3:::$S3_BUCKET/results/*"}
]}
EOF
provision_identity worker s3_worker

cat > /tmp/scoped-policy.json <<EOF
{"Version":"2012-10-17","Statement":[
  {"Effect":"Allow","Action":["s3:ListBucket","s3:GetBucketLocation"],"Resource":"arn:aws:s3:::$S3_BUCKET"},
  {"Effect":"Allow","Action":["s3:GetObject","s3:DeleteObject"],"Resource":["arn:aws:s3:::$S3_BUCKET/staging/*","arn:aws:s3:::$S3_BUCKET/attachments/*","arn:aws:s3:::$S3_BUCKET/results/*"]}
]}
EOF
provision_identity maintenance s3_maintenance
echo "S3 bucket and scoped identities ready: $S3_BUCKET"
