DO $$
BEGIN
    IF EXISTS (SELECT FROM resources WHERE secrets_ciphertext IS NOT NULL)
       OR EXISTS (SELECT FROM provisioners WHERE spec ? 'transit_ciphertext') THEN
        RAISE EXCEPTION 'Remove encrypted grants and provisioners before downgrading';
    END IF;
END $$;
ALTER TABLE resources DROP COLUMN secrets_ciphertext;
