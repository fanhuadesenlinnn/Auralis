class TrackModel {
  final String id;
  final String title;
  final String artist;
  final String album;
  final String albumId;
  final String artistId;
  final String coverArtId;
  final int durationSec;
  final int trackNumber;
  final int size;
  final String suffix;
  final bool starred;

  const TrackModel({
    required this.id,
    required this.title,
    required this.artist,
    required this.album,
    this.albumId = '',
    this.artistId = '',
    this.coverArtId = '',
    this.durationSec = 0,
    this.trackNumber = 0,
    this.size = 0,
    this.suffix = '',
    this.starred = false,
  });

  factory TrackModel.fromSubsonic(Map<String, dynamic> json) {
    return TrackModel(
      id: (json['id'] ?? '').toString(),
      title: (json['title'] ?? 'Unknown Title').toString(),
      artist: (json['artist'] ?? 'Unknown Artist').toString(),
      album: (json['album'] ?? 'Unknown Album').toString(),
      albumId: (json['albumId'] ?? '').toString(),
      artistId: (json['artistId'] ?? '').toString(),
      coverArtId: (json['coverArt'] ?? json['id'] ?? '').toString(),
      durationSec: (json['duration'] is num) ? (json['duration'] as num).toInt() : 0,
      trackNumber: (json['track'] is num) ? (json['track'] as num).toInt() : 0,
      size: (json['size'] is num) ? (json['size'] as num).toInt() : 0,
      suffix: (json['suffix'] ?? '').toString(),
      starred: json['starred'] != null,
    );
  }

  TrackModel copyWith({bool? starred}) {
    return TrackModel(
      id: id,
      title: title,
      artist: artist,
      album: album,
      albumId: albumId,
      artistId: artistId,
      coverArtId: coverArtId,
      durationSec: durationSec,
      trackNumber: trackNumber,
      size: size,
      suffix: suffix,
      starred: starred ?? this.starred,
    );
  }
}

class AlbumModel {
  final String id;
  final String name;
  final String artist;
  final String artistId;
  final String coverArtId;
  final int songCount;
  final int year;

  const AlbumModel({
    required this.id,
    required this.name,
    required this.artist,
    this.artistId = '',
    this.coverArtId = '',
    this.songCount = 0,
    this.year = 0,
  });

  factory AlbumModel.fromSubsonic(Map<String, dynamic> json) {
    return AlbumModel(
      id: (json['id'] ?? '').toString(),
      name: (json['name'] ?? json['title'] ?? 'Unknown Album').toString(),
      artist: (json['artist'] ?? 'Unknown Artist').toString(),
      artistId: (json['artistId'] ?? '').toString(),
      coverArtId: (json['coverArt'] ?? json['id'] ?? '').toString(),
      songCount: (json['songCount'] is num) ? (json['songCount'] as num).toInt() : 0,
      year: (json['year'] is num) ? (json['year'] as num).toInt() : 0,
    );
  }
}

class ArtistModel {
  final String id;
  final String name;
  final String coverArtId;
  final int albumCount;

  const ArtistModel({
    required this.id,
    required this.name,
    this.coverArtId = '',
    this.albumCount = 0,
  });

  factory ArtistModel.fromSubsonic(Map<String, dynamic> json) {
    return ArtistModel(
      id: (json['id'] ?? '').toString(),
      name: (json['name'] ?? 'Unknown Artist').toString(),
      coverArtId: (json['coverArt'] ?? json['id'] ?? '').toString(),
      albumCount: (json['albumCount'] is num) ? (json['albumCount'] as num).toInt() : 0,
    );
  }
}

class PlaylistModel {
  final String id;
  final String name;
  final String comment;
  final String coverArtId;
  final int songCount;

  const PlaylistModel({
    required this.id,
    required this.name,
    this.comment = '',
    this.coverArtId = '',
    this.songCount = 0,
  });

  factory PlaylistModel.fromSubsonic(Map<String, dynamic> json) {
    return PlaylistModel(
      id: (json['id'] ?? '').toString(),
      name: (json['name'] ?? 'Playlist').toString(),
      comment: (json['comment'] ?? '').toString(),
      coverArtId: (json['coverArt'] ?? '').toString(),
      songCount: (json['songCount'] is num) ? (json['songCount'] as num).toInt() : 0,
    );
  }
}

class LyricLine {
  final int timeMs;
  final String text;

  const LyricLine({required this.timeMs, required this.text});
}

class LyricsData {
  final bool synced;
  final List<LyricLine> lines;
  final String raw;

  const LyricsData({
    required this.synced,
    required this.lines,
    this.raw = '',
  });
}
