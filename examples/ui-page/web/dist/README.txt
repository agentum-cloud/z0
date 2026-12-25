The build of the board goes here, and git keeps this file alone, so that the Go program compiles with no Node.

In the repository of z0:       cd contrib/ui/web && pnpm install --frozen-lockfile && pnpm run consumer --write
In a folder of your own:       pnpm install && pnpm run build
