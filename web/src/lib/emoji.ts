import { get } from "./store.ts";

const GROUPS: Record<string, string> = {
  Smileys:
    "😀grinning 😃smiley 😄smile 😁grin 😆laughing 😅sweat_smile 🤣rofl 😂joy 🙂slight_smile 🙃upside_down 😉wink 😊blush 😇innocent 🥰smiling_hearts 😍heart_eyes 🤩star_struck 😘kissing_heart 😋yum 😛tongue 😜winky_tongue 🤪zany 🤑money_mouth 🤗hugging 🤭hand_over_mouth 🤫shushing 🤔thinking 🫡salute 🤐zipper_mouth 🤨raised_eyebrow 😐neutral 😑expressionless 😶no_mouth 😏smirk 😒unamused 🙄rolling_eyes 😬grimacing 😌relieved 😔pensive 😪sleepy 🤤drooling 😴sleeping 😷mask 🤒thermometer_face 🤕bandage 🤢nauseated 🤮vomiting 🥵hot_face 🥶cold_face 🥴woozy 😵dizzy 🤯exploding_head 🤠cowboy 🥳partying 😎sunglasses 🤓nerd 🧐monocle 😕confused 😟worried 🙁frowning 😮open_mouth 😲astonished 😳flushed 🥺pleading 🥹holding_back_tears 😨fearful 😰cold_sweat 😢cry 😭sob 😱scream 😖confounded 😞disappointed 😩weary 😫tired 🥱yawning 😤triumph 😡rage 😠angry 🤬cursing 😈smiling_imp 💀skull 💩poop 🤡clown 👻ghost 👽alien 🤖robot 😺smiley_cat 🙈see_no_evil 🙉hear_no_evil 🙊speak_no_evil",
  People:
    "👋wave 🤚raised_back_of_hand ✋raised_hand 🖖vulcan 👌ok_hand 🤌pinched_fingers 🤏pinching ✌️v 🤞crossed_fingers 🤟love_you 🤘metal 🤙call_me 👈point_left 👉point_right 👆point_up_2 👇point_down 👍thumbsup 👎thumbsdown ✊fist 👊punch 👏clap 🙌raised_hands 🫶heart_hands 👐open_hands 🤝handshake 🙏pray ✍️writing_hand 💪muscle 🧠brain 👀eyes 👁️eye 👄lips 👶baby 🧑person 👨man 👩woman 🧓older_person 🤦facepalm 🤷shrug 🙋raising_hand 💁tipping_hand 🙇bow 💃dancer 🕺man_dancing 🏃running 🧘meditation 👑crown 🎩tophat 🧢cap 👓glasses",
  Nature:
    "🐶dog 🐱cat 🐭mouse 🐹hamster 🐰rabbit 🦊fox 🐻bear 🐼panda 🐨koala 🐯tiger 🦁lion 🐮cow 🐷pig 🐸frog 🐵monkey 🐔chicken 🐧penguin 🐦bird 🦆duck 🦅eagle 🦉owl 🐺wolf 🐴horse 🦄unicorn 🐝bee 🐛bug 🦋butterfly 🐌snail 🐢turtle 🐍snake 🦖t_rex 🐙octopus 🦀crab 🐟fish 🐬dolphin 🐳whale 🦈shark 🌵cactus 🎄christmas_tree 🌲evergreen 🌴palm_tree 🍀four_leaf_clover 🍁maple_leaf 🌹rose 🌻sunflower 🌸cherry_blossom 🌍earth 🌙moon ⭐star 🌟glowing_star ✨sparkles ⚡zap 🔥fire 💥boom ❄️snowflake ☃️snowman 🌈rainbow ☀️sunny ⛅partly_sunny 🌧️rain 💧droplet 🌊ocean",
  Food:
    "🍎apple 🍌banana 🍉watermelon 🍇grapes 🍓strawberry 🍑peach 🍍pineapple 🥑avocado 🍆eggplant 🌶️hot_pepper 🌽corn 🥕carrot 🥔potato 🍞bread 🧀cheese 🥚egg 🥓bacon 🥞pancakes 🍗poultry_leg 🍔hamburger 🍟fries 🍕pizza 🌭hotdog 🌮taco 🌯burrito 🥗salad 🍝spaghetti 🍜ramen 🍣sushi 🍪cookie 🎂birthday 🍰cake 🍩doughnut 🍫chocolate 🍬candy 🍿popcorn ☕coffee 🍵tea 🥤cup_with_straw 🍺beer 🍻beers 🥂champagne_glass 🍷wine 🍸cocktail 🧊ice",
  Activities:
    "⚽soccer 🏀basketball 🏈football ⚾baseball 🎾tennis 🏐volleyball 🎱8ball 🏓ping_pong ⛳golf 🏆trophy 🥇first_place 🥈second_place 🥉third_place 🎮video_game 🕹️joystick 🎲game_die ♟️chess 🎯dart 🎳bowling 🎨art 🎬clapper 🎤microphone 🎧headphones 🎸guitar 🎹piano 🥁drum 🎉tada 🎊confetti 🎈balloon 🎁gift 🎃jack_o_lantern 🎆fireworks 🚗car 🏎️race_car 🚲bicycle ✈️airplane 🚀rocket 🛸ufo ⛵sailboat 🏠house 🏖️beach ⛰️mountain",
  Objects:
    "📱phone 💻computer 🖥️desktop ⌨️keyboard 🖱️mouse_device 💾floppy 📷camera 🎥movie_camera 📺tv ⏰alarm_clock ⏳hourglass 🔋battery 🔌plug 💡bulb 🔧wrench 🔨hammer ⚙️gear 🧲magnet 🔫water_pistol 💣bomb 🔪knife 🛡️shield 🔑key 🔒lock 🔓unlock 📦package 📌pushpin 📎paperclip ✂️scissors 📝memo 📚books 📖book 📅calendar 📈chart_up 📉chart_down 💰moneybag 💵dollar 💎gem 🔔bell 🔕no_bell 📢loudspeaker 🗑️wastebasket 🚽toilet 🛏️bed",
  Symbols:
    "❤️heart 🧡orange_heart 💛yellow_heart 💚green_heart 💙blue_heart 💜purple_heart 🖤black_heart 🤍white_heart 💔broken_heart 💕two_hearts 💯100 💢anger 💬speech_balloon 💤zzz ✅white_check_mark ☑️ballot_check ✔️check ❌x ⭕o 🚫no_entry_sign ⛔no_entry ❗exclamation ❓question ⚠️warning ♻️recycle ➕plus ➖minus ➡️arrow_right ⬅️arrow_left ⬆️arrow_up ⬇️arrow_down 🔄refresh ▶️play ⏸️pause 🔴red_circle 🟠orange_circle 🟡yellow_circle 🟢green_circle 🔵blue_circle 🟣purple_circle ⚫black_circle ⚪white_circle 🏁checkered_flag 🚩red_flag 🏳️‍🌈rainbow_flag 🏴‍☠️pirate_flag 🆗ok 🆒cool 🆕new 🔝top",
};

export interface EmojiChoice {
  name: string;
  value: string; // What reactions store: the character, or "name:id".
  text: string; // What goes in a message.
  id?: string;
}

export const EMOJI_GROUPS: { name: string; items: EmojiChoice[] }[] = Object.entries(GROUPS).map(([name, list]) => ({
  name,
  items: list.split(" ").map((e) => {
    const [, char, label] = /^(\P{ASCII}+)([a-z0-9_]+)$/u.exec(e)!;
    return { name: label, value: char, text: char };
  }),
}));

/** Custom emoji from every server you're in, usable everywhere, animated included. */
export function customEmoji(): { name: string; items: EmojiChoice[] }[] {
  return Object.values(get().guilds)
    .filter((g) => g.emojis.length)
    .map((g) => ({ name: g.name, items: g.emojis.map((e) => ({ name: e.name, value: `${e.name}:${e.id}`, text: `<:${e.name}:${e.id}>`, id: e.id })) }));
}

export function searchEmoji(query: string, limit = 200): EmojiChoice[] {
  const q = query.toLowerCase();
  const all = [...customEmoji(), ...EMOJI_GROUPS].flatMap((g) => g.items);
  const hits = all.filter((e) => e.name.toLowerCase().includes(q));
  return hits.sort((a, b) => Number(b.name.toLowerCase().startsWith(q)) - Number(a.name.toLowerCase().startsWith(q))).slice(0, limit);
}

/** Turns what people type (@name, #channel, :emoji:) into what is stored. */
export function encodeMessage(text: string, guildId: string, channelId: string): string {
  const s = get();
  const guild = s.guilds[guildId];
  const people = guild ? guild.members.map((m) => m.user) : (s.dms[channelId]?.recipients ?? []);
  const byName = new Map(people.map((u) => [u.username, u.id]));
  return text
    .split(/(```[^]*?```|`[^`\n]+`)/)
    .map((part, i) => {
      if (i % 2) return part; // Code stays exactly as typed.
      return part
        .replace(/(^|[\s(])@([A-Za-z0-9_.]{2,32})/g, (all, pre, name) => {
          for (let n = name.toLowerCase(); n; n = n.endsWith(".") ? n.slice(0, -1) : "") {
            const id = byName.get(n);
            if (id) return `${pre}<@${id}>${name.slice(n.length)}`;
          }
          return all;
        })
        .replace(/(^|[\s(])#([^\s#<>]+)/g, (all, pre, name) => {
          const c = guild?.channels.find((c) => c.type !== "category" && c.name === name);
          return c ? `${pre}<#${c.id}>` : all;
        })
        .replace(/(<)?:([A-Za-z0-9_]{2,32}):/g, (all, open, name) => {
          if (open) return all;
          return [...customEmoji(), ...EMOJI_GROUPS].flatMap((g) => g.items).find((e) => e.name === name)?.text ?? all;
        });
    })
    .join("");
}

/** The reverse, for editing. */
export function decodeMessage(text: string, guildId: string): string {
  const s = get();
  return text
    .replace(/<@([0-9a-z]{26})>/g, (all, id) => (s.users[id] ? "@" + s.users[id].username : all))
    .replace(/<#([0-9a-z]{26})>/g, (all, id) => {
      const c = s.guilds[guildId]?.channels.find((c) => c.id === id);
      return c ? "#" + c.name : all;
    });
}
