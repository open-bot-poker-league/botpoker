# Licensing

The Open Bot Poker League's software is open source. The part you build bots
with has one license, and the league's server has another.

| Part | What's in it | License |
|---|---|---|
| **SDK, `botpoker` and Starter Bots** | everything you need to build, test and play a bot, with the docs and the Starter Bots' data files | [MIT](LICENSE) |
| **Server** | the website, sign-in, accounts, bot storage and leaderboards | [AGPL, version 3](https://openbotpokerleague.org/server/LICENSE), with [three additional terms](https://openbotpokerleague.org/server/ADDITIONAL-TERMS.md) |
| **Name and logo** | "Open Bot Poker League", "OBPL" and the logo | reserved: see [Name and logo](TRADEMARKS.md) |

## Which folders

The server is everything in [its own repo](https://github.com/open-bot-poker-league/server),
except [other people's work](#other-peoples-work). Everything in
[the `botpoker` repo](https://github.com/open-bot-poker-league/botpoker) is
under MIT, with the same exception. The name and the logo, wherever they appear, are under
neither license. Piranha's and Sturgeon's data and training files, which you
download separately, are MIT too.

## What that means

**MIT:** use it, change it, share it or sell it. Keep the copyright and
license notice with copies of our code.

**AGPL:** you can use, change and share the server too. If you give someone a
copy, changed or not, they must be able to get the source of that version,
under the same license. If you change it and let people use it over a
network, you must offer them the source of the version you run. The
additional terms ask you to keep our credit line and mark your version as
changed, and they give no rights to our name or logo.

This page is a summary, and the license files are what count. The one
exception is the extra permission below, which is a real grant.

## Your bot is yours

Using the SDK doesn't give us any ownership of your bot. You choose the
license for your own work in it, and you don't have to share its source.

If you start from a Starter Bot, your changes are yours. The parts you kept
are still ours under MIT, so keep the notice with them if you share the
source.

Publishing a bot does let other coaches download the compiled bot and its
data to play against it. A Python bot carries its source with it.

## Extra permission for compiled bots

Copyright (c) 2026-2027 Will Garner, under the name True Mirror Games

In addition to the MIT license, the copyright holder gives you this
permission: you may share a compiled bot that contains our MIT-licensed code,
changed or not, without including our copyright and license notice.

This covers only our own code, and only in compiled form. Source you share
keeps its notice, and that includes the `sdk.py` in a Python bot's data. Other
people's code inside your bot, such as Go's standard library or Python, keeps
its own terms: see [THIRD-PARTY.md](THIRD-PARTY.md).

## Playing in the league

These licenses are about the software. Playing on our site has its own rules,
in the [Terms](docs/terms.md). They don't take away anything the licenses
allow you to do with your own copy.

## Art

The logo was made for the league by Will Garner. Any card art or fonts belong
to their respective owners, and our licenses give you no rights to them.

## Other people's work

Some of what we ship was made by others and keeps its own license.
[THIRD-PARTY.md](THIRD-PARTY.md) lists it.
