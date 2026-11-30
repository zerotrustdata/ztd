#!/usr/bin/env bash
# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
#
# Creates the Stripe product, one-time price, and Payment Link for one dataset
# bundle in src/content/datasets.ts, then prints the `checkout` value for its
# catalog entry. The Payment Link redirects to the claim page with the Checkout
# Session ID, which the Worker in worker/ verifies. See RUNBOOK.md, "Sell
# evaluation dataset bundles".
#
# Usage: scripts/stripe-dataset-link.sh <dataset-id> <product-name> <unit-amount-cents> [description]
#
# Requires a Stripe CLI logged in to the account (`stripe login`) and jq.
# STRIPE_MODE   live (default) or test
# CLAIM_ORIGIN  claim page origin (default https://next.opendevops.ai)
# CURRENCY      ISO currency code (default usd)
set -euo pipefail

if [ "$#" -lt 3 ] || [ "$#" -gt 4 ]; then
  echo "usage: $0 <dataset-id> <product-name> <unit-amount-cents> [description]" >&2
  exit 2
fi

dataset_id=$1
product_name=$2
unit_amount=$3
description=${4:-}
claim_origin=${CLAIM_ORIGIN:-https://next.opendevops.ai}
currency=${CURRENCY:-usd}

case "${STRIPE_MODE:-live}" in
  live) mode=(--live) ;;
  test) mode=() ;;
  *) echo "STRIPE_MODE must be live or test" >&2; exit 2 ;;
esac
case "$unit_amount" in
  '' | *[!0-9]*) echo "unit-amount-cents must be a whole number of cents" >&2; exit 2 ;;
esac
for tool in stripe jq; do
  command -v "$tool" >/dev/null 2>&1 || { echo "$tool is not on PATH" >&2; exit 1; }
done

# A second run would create a second product and Payment Link for the same bundle.
existing=$(stripe products search ${mode[@]+"${mode[@]}"} --query "metadata['dataset_id']:'$dataset_id'" | jq -r '.data[0].id // empty')
if [ -n "$existing" ]; then
  echo "product $existing already carries dataset_id $dataset_id; reuse its Payment Link or archive it first" >&2
  exit 1
fi

product_args=(-d "name=$product_name" -d "metadata[dataset_id]=$dataset_id")
if [ -n "$description" ]; then
  product_args+=(-d "description=$description")
fi
product=$(stripe products create ${mode[@]+"${mode[@]}"} "${product_args[@]}" | jq -er .id)
echo "product: $product" >&2

price=$(stripe prices create ${mode[@]+"${mode[@]}"} \
  -d "product=$product" \
  -d "unit_amount=$unit_amount" \
  -d "currency=$currency" \
  -d "metadata[dataset_id]=$dataset_id" | jq -er .id)
echo "price:   $price" >&2

link=$(stripe payment_links create ${mode[@]+"${mode[@]}"} \
  -d "line_items[0][price]=$price" \
  -d "line_items[0][quantity]=1" \
  -d "after_completion[type]=redirect" \
  -d "after_completion[redirect][url]=$claim_origin/datasets/claim?session_id={CHECKOUT_SESSION_ID}" \
  -d allow_promotion_codes=true \
  -d "metadata[dataset_id]=$dataset_id")

echo "checkout for $dataset_id in src/content/datasets.ts:" >&2
echo "$link" | jq -e '{url, paymentLinkId: .id}'
