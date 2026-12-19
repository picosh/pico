-- pgs stopped serving pico and pubkeys projects when web tunnels were removed.
UPDATE projects
SET acl = '{"type":"private","data":[]}'::jsonb
WHERE acl->>'type' IN ('pico', 'pubkeys');
