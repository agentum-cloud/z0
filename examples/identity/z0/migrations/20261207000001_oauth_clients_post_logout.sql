-- Add the member post_logout_redirect_uris of the client: where a logout it asked for may return to
ALTER TABLE "oauth_clients" ADD COLUMN "post_logout_redirect_uris" jsonb NULL;
