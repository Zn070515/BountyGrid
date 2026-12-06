ALTER TABLE execution_receipts
    ADD COLUMN generation BIGINT NOT NULL DEFAULT 0;
