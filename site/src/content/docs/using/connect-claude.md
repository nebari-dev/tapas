---
title: Connect Claude
description: Add Tapas to Claude on the web or Claude Desktop as a custom connector, signed in as you.
sidebar:
  order: 7.5
---

When your admin has turned it on, you can add Tapas to Claude (claude.ai or Claude Desktop) and ask Claude about your apps and jobs. Claude signs in as you, sees what you can see, and can propose changes that you approve in Tapas. Your admin gives you two things: the MCP address (`https://<tapas address>/mcp`) and the client id (usually `tapas-mcp`).

1. In Claude, open the [Connectors directory](https://claude.ai/customize/connectors), select **Add**, then **Add custom connector**. On a Team or Enterprise plan an organization owner does this once, in **Organization settings, Connectors**, and members then connect with their own account.
2. Enter the MCP address and click **Continue**.
3. Under **OAuth client**, choose **Your own OAuth client** and enter the client id. Leave the secret empty.
4. Click **Add**, then **Connect**. Claude opens your organization's sign-in page: sign in as usual, and allow what Claude asks for.

The connector is saved to your Claude account, so Claude Desktop has it too. Its sign-in settings cannot be changed later: to change them, remove the connector and add it again.

What Claude can do is what an agent with a [Propose token](/using/ask-ai/#coding-agents-mcp) can do: read your apps, jobs and plans, and propose changes. A proposal waits at the top of **Activity**, and at the link Claude shows you, until you approve or decline it in the browser. Claude can never approve one itself.

Claude cannot write to your home folder, so when you ask it to turn something it made (a page, a small site) into an app, it proposes the new app together with its files. The card lists every file with its size, and you can open each text file to read it before you approve. Nothing is written until you click **Create app**; then the files go to a new folder, `deploys/<app name>` in your home, and the app is made on them in one step.

Claude's access is not an API token: it is not listed under **Settings, Tokens**, and revoking your tokens there does not end it. To disconnect, remove the connector in Claude. Your admin can also end Claude's access in Keycloak, for you or for everyone.
