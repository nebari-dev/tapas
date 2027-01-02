---
title: Home
description: Arrange your first page from blocks, set each one, and put your apps on it.
sidebar:
  order: 0
---

Home is the page you land on. It is made of blocks on a grid. Everyone starts with the same three: **Today**, **New updates** and **Recent apps**. The greeting is not shown by default. Add it as a block if you want it. You can arrange your own Home. Your arrangement is yours alone, and it follows you to any browser you sign in from.

## Arrange Home

Select the **Customize** button at the bottom right corner of the window on Home. Then:

- **Move a block** by dragging it. The other blocks make room as you go, and a dashed outline shows where it lands.
- **Resize a block** by pulling its right edge, its bottom edge or its bottom-right corner.
- **Set a block** with the settings button on the block. Its settings open in a panel at the right of the window. Home stays in use beside it, so each change shows on the block as you make it, and you can still move blocks. The panel also sets the block's width and height in numbers, duplicates a block that Home can hold more than one of, and removes it. Close it with its close button or `Esc`.
- **Remove a block** with the trash button. You can add it back later.
- **Add a block** with **Add block**. It is added under the others.
- **Give a block a background** in its settings: none, an outline, or a card.

With the keyboard, move focus to a block. The arrow keys move it one cell. Shift and the arrow keys resize it. **Undo** and **Redo** are in the bar, and on `Ctrl+Z` and `Ctrl+Shift+Z` (`Cmd` on a Mac).

Nothing is kept until you select **Save**. **Cancel** leaves Home as it was. If you follow a link to another page, reload or close the tab with changes not saved, you are asked first.

**Reset to default** removes your arrangement and brings the standard Home back. It does not touch your apps, workflows or files.

On a narrow screen, such as a phone, the blocks stack in one column in reading order, and Home cannot be arranged there.

## Pages

Home can have up to 8 pages, each with blocks of its own. With more than one, they show as tabs at the top of Home, and the first is the one Home opens on.

While you arrange Home, **Add page** makes a new one. Type in the open page's tab to name it. The trash button beside the name removes the page, and the last page cannot be removed. Pages are saved with the rest when you select **Save**.

## Blocks

| Block | What it shows | Settings |
|---|---|---|
| **Greeting** | The date, a greeting, a line on your day and a graphic. | How an image of yours fits its space. The greeting, in your own words or by the time of day, and whether your first name follows it. The graphic: a drawing for the time of day, one drawing always, an image from your files, or none. Whether it animates. Whether the date and the line on your day show. |
| **Today** | A day's workflow runs and meetings. Pick a day in the week to see it. | What it lists: workflows, calendar events, or both. Layout: list and details side by side, details under the list, or list only. Whether the week shows. Whether meetings you declined show. |
| **New updates** | The newest things that changed for you: workflow runs, shares, approvals and apps. | How many updates show, and how many sit side by side. |
| **Recent apps** | Your apps, running ones first. | All apps or running ones only. Whether apps shared with you are included. Apps that always show first. Cards per row and rows. |
| **App** | One of your apps, or one shared with you, running inside Home. | Which app. The page of the app it opens at. Zoom, from 50% to 125%. Whether it reloads every 1, 5 or 15 minutes. |
| **Workflows** | Your workflows and when each runs. | All, scheduled only, or those that need a look. How many show. |
| **Ask pi** | A box that starts a chat. | The hint in the box. |
| **Shortcuts** | Buttons to the pages you start from. | Which buttons show. |
| **Note** | A few lines of your own. Addresses become links. | Text and text size. |
| **Recent chats** | Your latest conversations with pi. | How many show. |
| **Files** | A folder of your home. | Which folder. Order: changed last first, or by name. How many show. |
| **Approvals** | What your agents ask to do. You approve or decline each one in place. | How many show. |
| **Workflow result** | What one workflow's last run made: a page, a picture, or a link to the file. | Which workflow. |
| **Links** | Addresses you open often, as buttons. | The links, one on each line: a name, then the address. |
| **Image** | A picture from your home folder. | Which picture. How it fits. What it shows, for a screen reader. |
| **Storage** | How much of your home folder is used, where the platform measures it. | None of its own. |

Every block but the Greeting has a title you can change and can hide. An App block's title is the app's name until you give it another.

A block keeps the size you give it. When its content is taller, the block scrolls.

For the Greeting's image and the Image block, select **Choose** to pick a PNG, JPEG, GIF, WebP or SVG file from your home folder, or type its path, such as `pictures/team.png`.

A page a workflow made shows in a frame that cannot reach the network or the rest of Home.

## Apps on Home

An **App** block runs the app in the page, so a dashboard or a notebook sits beside the rest of your Home. A few things to know:

- The app must be running. A stopped app shows **Start**. Nothing starts by itself.
- What an app on Home asks of its server counts as use. An app that keeps loading data while Home is open is not stopped for being idle.
- Apps show inside Home only where your administrator gave every app an address of its own. Elsewhere the block links to the app, which opens in a new tab. See [App addresses](/admin/app-addresses/).
- An app someone else shared with you does not load by itself. The block names who shared it and shows **Show app**. Your own apps load when Home opens.
- A shared app's block always shows its title bar, with who shared it, even when you turn the title off. Inside Home a shared app cannot open new windows, download files or write to your clipboard. Open it in its own tab for those.
- An app on Home cannot open dialog boxes or go full screen. Open it in its own tab for those.
- Some apps refuse to be shown inside another page. The block stays empty for those. Open the app in its own tab with the arrow in the block's title bar.
