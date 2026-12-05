-- Customer contact details are now encrypted in their columns; these keyed
-- hashes (blind indexes) let erasure and export requests find a customer's
-- payments by email or phone without decrypting every row.
ALTER TABLE payments ADD COLUMN customer_email_index TEXT NOT NULL DEFAULT '';
ALTER TABLE payments ADD COLUMN customer_phone_index TEXT NOT NULL DEFAULT '';

CREATE INDEX payments_customer_email_idx ON payments (merchant_id, customer_email_index) WHERE customer_email_index <> '';
CREATE INDEX payments_customer_phone_idx ON payments (merchant_id, customer_phone_index) WHERE customer_phone_index <> '';
