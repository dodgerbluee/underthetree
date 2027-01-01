# Under the Tree

Angular and Go gift tracker with private lists, optional prices, recipient history, and sharing. A list belongs to one group and year. An owner can grant a user **Viewer** or **Editor** access by entering their app username. Comparisons include gifts from lists the signed-in user can open.

## Run locally

Requires Node.js 24 and Go 1.26 or later.

```sh
npm --prefix web ci
npm --prefix web run build
go build -o christmas .
./christmas
```

Open <http://127.0.0.1:8080> and create the first account before giving others access to the site. That account is an instance admin and can add more people under **Admin > Users**.

If an admin forgets their password, run `./christmas user THEIR_USERNAME` and type a new password of at least 10 characters. In the container, run `docker exec -it CONTAINER docker-entrypoint.sh user THEIR_USERNAME`. This also re-enables the account if it was disabled.

SQLite data defaults to `christmas.db`. Set `DATA_DIR` to use a different directory or `DATABASE_PATH` to override the full file path. Set `ADDR` to change the listening address, or `WEB_DIR` to override the Angular build directory.

Run `make check` before a pull request. It runs the same checks as GitHub Actions: formatting, `go vet`, the Go tests, the web unit tests, the build, and the main screens in a browser at phone and desktop size. The browser needs one install first: `cd web && npx playwright install chromium`. If port 8124 is taken, set `BROWSER_TEST_PORT`.

## Single sign-on

Works with Authentik and other OpenID Connect providers, as many as you like. Each has its own button on the sign-in page, and all of them use the same callback address. Usernames and passwords always keep working beside it, so a problem with the provider never locks everyone out.

1. Set `PUBLIC_URL` to the HTTPS address of the app, such as `https://gifts.example.com`, and put an HTTPS reverse proxy in front of it.
2. Open **Admin > Sign-in**, choose **Add provider** and copy the callback address into a confidential OAuth2/OpenID provider. Enable the authorization code flow and the `openid`, `profile` and `email` scopes, or change **Scopes** to what your provider offers. `openid` is always asked for. A provider that was set up before this field existed keeps `openid` and `profile`.
3. Enter the provider's issuer address, client ID and client secret in the same window. **Test** checks all three without saving and without anyone signing in. It uses the saved secret only for the address and client ID it was saved with. Adding a provider, changing its address, client ID or secret, or turning it on asks for your own password.

New people need an account first, unless you turn on **Create accounts** for the provider. Then anyone it lets in gets an account the first time they sign in. Updating the app keeps the choice of a provider you already have. If their username already exists here, the app asks for that account's password once and connects the two, whether or not new accounts are allowed. A matching username never connects accounts by itself. Someone already signed in can also connect under **Settings > Account**, which lists the providers they are connected to. One person can connect several.

Changing a provider's address means everyone connects to it again. Removing a provider deletes everyone's connection to it, also if you add the same one again later. Accounts, passwords and open sessions stay. To pause a provider, turn it off instead.

To start signing in from a link elsewhere, use `/api/auth/oidc`. It goes to the first provider that is on. Add `?provider=` and the last part of a button's address on the sign-in page to choose another.

The client secret is encrypted with `secret.key`, a file created beside the database. If you lose that file, passwords still work and you enter the client secret again.

## Users and sign-in limits

**Admin > Users** shows everyone and when they last signed in. Press a person to change their details, set a new password, make them an instance admin, or disable them. Making someone an instance admin or setting their password asks for your own password. An admin without one needs another admin, or the reset command under [Run locally](#run-locally), to set it first. Instance admins manage users, sign-in and logs. They cannot open other people's gift lists. **Admin > Logs** lists sign-ins, changes and refused requests as they happen, without naming gifts. Someone who owns gift lists can be disabled but not deleted.

For someone who uses single sign-on, **Disconnect** beside a provider in the same window removes that connection and signs them out everywhere. They need a password first, and can connect again with it, so disable the account to keep someone out. Disconnect your own under **Settings > Account**.

Sign-in allows 12 attempts a minute from one address and 30 a minute for one account, except from an address that has signed in to it since the last restart. Behind a reverse proxy, the address comes from `X-Forwarded-For`. It is only believed when the proxy connects from a private address, so do not expose the app's own port to the internet.

A sign-in ends after 12 hours without use, and after 7 days at most.

Confirming your current password while signed in allows 10 attempts a minute on each device, counted separately from sign-ins. An account without a password cannot change its username or email until an administrator sets one.

## Import the spreadsheets

Run a dry run first. It reports source cells whose prices or assignments need review.

```sh
./christmas import -year 2024 '[OFFICIAL]Kids Christmas List 2024.xlsx'
./christmas import -year 2025 'Christmas 25.xlsx'
./christmas import -year 2026 'Christmas 26.xlsx'
```

After reviewing the report, repeat each desired command with `-owner alice -commit` before the workbook path. Use the actual app username for the owner. Import inserts gifts into **Kids** and **Extended Family** as applicable. New lists start private. Rerunning the same import leaves existing source rows untouched. The importer preserves gift numbers and leaves ambiguous prices and purchase status unspecified. It reports subtotal, placeholder, and supplemental note cells that need manual review.

The 2026 workbook’s Family tab repeats the 2025 gift entries. If that tab is a carryover, use `-sheet Kids` for the 2026 import.

## Deploy with Portainer

GitHub Actions publishes `linux/amd64` and `linux/arm64` images to `ghcr.io/dodgerbluee/underthetree`. Pushes to `main` publish `dev` and `sha-<commit>` tags. Run **Promote to latest** in GitHub Actions to publish the tested `dev` image as `latest` and create a GitHub release. To go back, run it with an earlier version.

The release number is built into the image and shown in the account menu. It comes from `VERSION`. If that version is already released, the build uses the next patch number, so edit `VERSION` only for a minor or major release.

Set the stack's `PUBLIC_URL` to your HTTPS app URL and point your reverse proxy at the Docker host on port 8080.

```yaml
services:
  underthetree:
    image: ghcr.io/dodgerbluee/underthetree:latest
    restart: unless-stopped
    ports:
      - "8080:8080"
    environment:
      PUBLIC_URL: "${PUBLIC_URL:?Set PUBLIC_URL to your HTTPS URL}"
    volumes:
      - christmas-data:/data

volumes:
  christmas-data:
```

Earlier versions called this variable `PUBLIC_ORIGIN`. That name still works, so an existing stack needs no change.

Named volumes and bind mounts both work at `/data`. For a bind mount, replace `christmas-data:/data` with `/docker/underthetree:/data` and remove the top-level volume. The app runs as user 10001. On start, the container gives that user the folder itself, if it cannot write there yet, and the files the app makes: the database, its copies and `secret.key`. Anything else in the folder keeps its owner. If the container is not allowed to do that, it keeps running as root and says so in its log. With `cap_drop: ALL`, add `user: "10001:10001"` and give the folder and those files to that user yourself.

## Back up and upgrade

`/data` holds `christmas.db` and `secret.key`. Stop the container before copying the folder, or the copy may miss recent changes.

An upgrade that changes the database first saves a copy beside it, such as `christmas.db.before-v2`. To go back, stop the app, delete `christmas.db`, `christmas.db-wal` and `christmas.db-shm`, rename the copy to `christmas.db`, and start the earlier version. Delete the copy once you are happy with the upgrade, because one made from a version before 0.8 holds the single sign-on client secret unencrypted. Version 6 of the database keeps the provider you have, with its settings and the people connected to it, and deletes connections to providers you removed before.

Versions before accounts had their own admin page read `AUTH_MODE` and `OIDC_*` variables. They are imported once and can then be removed. If password sign-in was turned off, it is on again after upgrading.

Keep the same volume when upgrading to retain users, gift lists, and sign-in settings. To import Excel, mount the file read-only into a one-off container alongside the same data volume and pass the container path to the `import` command.

## Your data

**Settings > Your data** exports your profile, your gift lists with their history, and your checklist as one JSON file. Lists that others share with you are left out, so the file never tells you what someone else plans to give. You can also delete your account there, unless you own gift lists or are the only administrator. An administrator can disable an account with gift lists instead, which keeps them.

## Sales tax

Set your rate in **Settings > Gifts**. In a gift dialog, **Add tax** rounds the estimated tax to the nearest cent and updates the price before saving.

Use **Add recipient** for a gift that goes to more than one person. **Split** divides the price across the selected recipients to the cent. **Duplicate** gives each recipient the full price. Use the group field to move a gift to another group in the same year. **Stocking** items have their own badge. Their prices contribute to total value, but they do not count as gifts or advance gift numbering. **Wish List** entries stay visible and are excluded from the gift count.

## Organizing gifts

Drag the six-dot grip next to a recipient’s name onto another card to change the order. You can also use **List options > Recipient order**. Everyone sharing that group and year sees the same order.

Drag a gift by its grip. Drop near an edge to reorder, or in the middle of another gift for that recipient to combine them. You can also select two items and choose **Combine into one gift**. Review the recipient and all items, then choose **Merge gifts**. Cancel leaves the order and selection unchanged. Combined gifts appear in one row with a shared price total. Tap the names to view or edit each item’s price, notes, giver and status, or choose **Separate gifts**. Choose **Edit all items** to update status, giver, category (including Stocking), or notes together. Fields set to **No change** retain each item’s original value. Use **Select** to set **Status** or **From** across rows and recipients. Both changes apply to every item in each selected row. Moving a single item to another recipient or group takes it out of the combined gift.

The summary tracks **Purchased**, **Received**, and **Wrapped** as cumulative percentages of **Total gifts**. Mark a gift Received when it arrives. A wrapped gift counts toward all three percentages. Wish List and Stocking items are excluded. A combined gift counts once and reaches each stage when all its included items do.

Purchased, received, and wrapped gifts share a sequence with imported gifts that have a positive numeric label and unspecified status. Each recipient starts at 1. A combined gift takes one number when any item qualifies. Reordering updates the displayed numbers and preserves the original labels.

## Christmas Checklist

The **Christmas Checklist** tab opens your personal checklist for the selected year. It works even if you have no gift lists. Choose **Add task** and pick **Yearly** to have it appear unchecked each new year, or **One-time** to keep it in just the selected year. Use the year arrows to review earlier checkmarks or plan ahead. Removing a yearly task stops it from the selected year onward and preserves earlier years.


## Gift history

Open the group dropdown and choose **Gift history** to see the gift changes for that group and year, newest first. Everyone with access to the list can see the recipient, gift names, action, username, and time. History begins when this version is installed. It includes merges, separations, reordering, additions, edits, bulk changes, moves between lists, and deletions. Gift names remain in history after deletion.

## License

[PolyForm Noncommercial 1.0.0](LICENSE). Free to use, change and share for noncommercial purposes.
