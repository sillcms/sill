# Entries list

The entries list shows posts and pages in the admin. This page covers choosing its columns, and saving a set of filters as a named view that you can reopen, share or open by default.

## Choose columns

On a screen at least 768 px wide, **View** opens the list's sort, columns, rows per page and **Compact rows** settings. **Name** is always shown. The other columns are Stage, Author, Revision note, Updated by, Updated, Tags, Categories, Language and Publish date; the first five are on until you change them.

Turn a column on or off with its switch. To reorder columns, drag one or use its up and down arrows.

Your column choice is saved to your account, separately for all entries, posts and pages. **Rows per page** and **Compact rows** are saved in the browser instead.

## Save and reopen a view

The button beside the filters reads **All entries**, or the name of the open view.

1. Set the search, filters, sort and columns you want.
2. Open the button's menu and choose **Save view…**.
3. Enter a name of at most 80 characters and choose **Save view**.

A view stores the content type, search, stage, author, category, tag, sort and columns. It stores a language only when the list's address has one (`lang=<code>`); otherwise the view lists entries in the language chosen in the top bar.

To reopen a view, choose it under **My views** or **Shared views**. Its id is in the address as `?view=<id>`, so you can bookmark or copy the address. A personal view's address opens only for its owner.

**All entries** leaves the view and clears the filters it stored.

## Change a view

Changing the search, a filter, the sort or **Rows per page** while a view is open adds `(edited)` to its name on the button. The stored view does not change until you choose **Overwrite “\<name\>” with these**, which stores the current filters, sort and columns.

A view saved in the admin always stores columns, so column changes made while it is open are temporary and are not saved to your account. They do not add `(edited)`. **Overwrite** keeps them in the view.

**Rename…** changes only the name. **Delete…** asks for confirmation and leaves the entries as they are.

## Open a view by default

With a view open, choose **Open this view first** to make it your default. The menu then marks it **Default**. The default opens when you go to `/entries` with no filters in the address. The **Posts** and **Pages** links in the sidebar set a content type, so they open without it.

Choose **Stop opening this view first** to clear the default. Deleting a shared view clears it for everyone who had it as their default.

## Share a view

Administrators can choose **Share with everyone** when they save a view. Everyone who can read entries can then open it and make it their default. A view stays personal or shared: to share a personal view, open it and save it again with **Share with everyone**.

| Action | Contributor, author, editor | Administrator |
| --- | --- | --- |
| Choose columns, set a default view | Yes | Yes |
| Save, overwrite, rename and delete your own views | Yes | Yes |
| Open a shared view | Yes | Yes |
| Save, overwrite, rename and delete shared views | No | Yes |

The admin never lists another user's personal views, not even for administrators. An administrator who [views the admin as that user](admin.md#view-the-admin-as-another-user) does see them. A user can have at most 50 personal views, and the site at most 100 shared views.

The routes and the capabilities they need are in the [API reference](../reference/api.md).
