-- The audit parent is canonically public.audit_logs: the API writer,
-- partition retention, and generated queries all address it there.
-- Migration 0003 created it unqualified, so an installation whose
-- migration role had a non-public search_path has the parent in
-- another schema, where retention never maintained its partitions.
-- Move a lone non-public partitioned audit_logs parent into public.
-- No-op when public.audit_logs already exists (the normal case) or
-- when there is no audit parent yet.
DO $$
DECLARE
	parent_schema text;
	parent_count int;
BEGIN
	IF to_regclass('public.audit_logs') IS NULL THEN
		SELECT count(*), min(n.nspname)
		INTO parent_count, parent_schema
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relname = 'audit_logs'
		  AND c.relkind = 'p'
		  AND n.nspname <> 'public';
		IF parent_count = 1 THEN
			EXECUTE format('ALTER TABLE %I.audit_logs SET SCHEMA public', parent_schema);
		ELSIF parent_count > 1 THEN
			RAISE EXCEPTION 'multiple non-public audit_logs parents found; move the correct one to public manually';
		END IF;
	END IF;
END $$;
